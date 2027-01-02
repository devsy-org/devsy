package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"strconv"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/desktop"
	"github.com/devsy-org/devsy/internal/desktopclient"
	devsyopen "github.com/devsy-org/devsy/internal/open"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/workspaceaddress"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/spf13/cobra"
)

func NewDesktopCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "desktop",
		Short: "Use a workspace's virtual desktop (experimental)",
	}
	cmd.AddCommand(newDesktopOpenCmd(globalFlags))
	cmd.AddCommand(newDesktopScreenshotCmd(globalFlags))
	cmd.AddCommand(newDesktopClickCmd(globalFlags))
	cmd.AddCommand(newDesktopTypeCmd(globalFlags))
	cmd.AddCommand(newDesktopKeyCmd(globalFlags))
	return cmd
}

type desktopOpenCmd struct {
	*flags.GlobalFlags

	noBrowser bool
}

type desktopOpenResult struct {
	Workspace string `json:"workspace"`
	URL       string `json:"url"`
}

func newDesktopOpenCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &desktopOpenCmd{GlobalFlags: globalFlags}
	command := &cobra.Command{
		Use:   "open <workspace-name>",
		Short: "Open the desktop in your browser",
		Args:  cobra.ExactArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			return cmd.run(cobraCmd.Context(), cobraCmd.OutOrStdout(), args[0])
		},
		ValidArgsFunction: completion.WorkspaceCompleter(cmd.GlobalFlags),
	}
	command.Flags().BoolVar(&cmd.noBrowser, "no-browser", false,
		"Print the address without opening a browser")
	return command
}

func (cmd *desktopOpenCmd) run(ctx context.Context, out io.Writer, selector string) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	result, err := cmd.link(ctx, selector)
	if err != nil {
		return err
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(out).Encode(result)
	}
	if _, err := fmt.Fprintln(out, result.URL); err != nil {
		return err
	}
	if cmd.noBrowser {
		return nil
	}
	if err := devsyopen.Run(result.URL); err != nil {
		log.Warnf("could not open a browser, open the address above yourself: %v", err)
	}
	return nil
}

func (cmd *desktopOpenCmd) link(ctx context.Context, selector string) (desktopOpenResult, error) {
	var result desktopOpenResult
	address, err := findDesktopAddress(ctx, cmd.GlobalFlags, selector)
	if err != nil {
		return result, err
	}
	client, err := desktopclient.Find(cmd.Context, cmd.Provider, address.Workspace)
	if err != nil {
		return result, err
	}
	password, err := client.Password(ctx)
	if err != nil {
		return result, err
	}
	result.Workspace = address.Workspace
	result.URL, err = desktopURL(address.URL, password)
	return result, err
}

func findDesktopAddress(
	ctx context.Context,
	globalFlags *flags.GlobalFlags,
	selector string,
) (workspaceaddress.Address, error) {
	addresses := &addressesCmd{GlobalFlags: globalFlags}
	all, err := addresses.addresses(ctx)
	if err != nil {
		return workspaceaddress.Address{}, err
	}
	found := selectAddresses(all, selector)
	if len(found) == 0 {
		return workspaceaddress.Address{}, fmt.Errorf(
			"%w: %q has no address, start it with 'devsy workspace up %s --desktop'",
			clierr.ErrWorkspaceNotRunning, selector, selector)
	}
	return found[0], nil
}

func desktopURL(workspaceURL, password string) (string, error) {
	link, err := url.Parse(workspaceURL)
	if err != nil {
		return "", err
	}
	link.Host = desktop.AddressName + "." + link.Host
	link.Path = "/"
	link.Fragment = "password=" + password
	return link.String(), nil
}

func newDesktopScreenshotCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	var target, task string
	command := &cobra.Command{
		Use:   "screenshot <workspace-name>",
		Short: "Save a picture of the screen, or the pictures an agent task took",
		Args:  cobra.ExactArgs(1),
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			client, err := desktopclient.Find(globalFlags.Context, globalFlags.Provider, args[0])
			if err != nil {
				return err
			}
			if task != "" {
				return saveTaskScreenshots(cobraCmd, client, task, target)
			}
			return saveScreenshot(cobraCmd, client, target)
		},
		ValidArgsFunction: completion.WorkspaceCompleter(globalFlags),
	}
	command.Flags().StringVarP(&target, "output", "o", "",
		"File to write, - for standard output, or a folder with --task")
	command.Flags().StringVar(&task, "task", "",
		"Download the pictures this agent task took")
	return command
}

func saveScreenshot(command *cobra.Command, client *desktopclient.Client, path string) error {
	picture, err := client.Screenshot(command.Context())
	if err != nil {
		return err
	}
	if path == "-" {
		_, err = command.OutOrStdout().Write(picture)
		return err
	}
	if path == "" {
		path = client.Record.Workspace + ".png"
	}
	if err := os.WriteFile(path, picture, 0o600); err != nil {
		return err
	}
	_, err = fmt.Fprintln(command.OutOrStdout(), path)
	return err
}

func saveTaskScreenshots(
	command *cobra.Command,
	client *desktopclient.Client,
	task, folder string,
) error {
	if folder == "" {
		folder = client.Record.Workspace + "-" + task + "-screenshots"
	}
	saved, err := client.TaskScreenshots(command.Context(), task, folder)
	if err != nil {
		return err
	}
	if len(saved) == 0 {
		return fmt.Errorf("task %q took no screenshots", task)
	}
	for _, path := range saved {
		if _, err := fmt.Fprintln(command.OutOrStdout(), path); err != nil {
			return err
		}
	}
	return nil
}

func desktopAction(
	globalFlags *flags.GlobalFlags,
	command *cobra.Command,
	act func(context.Context, *desktopclient.Client, []string) error,
) *cobra.Command {
	command.RunE = func(cobraCmd *cobra.Command, args []string) error {
		client, err := desktopclient.Find(globalFlags.Context, globalFlags.Provider, args[0])
		if err != nil {
			return err
		}
		return act(cobraCmd.Context(), client, args[1:])
	}
	command.ValidArgsFunction = completion.WorkspaceCompleter(globalFlags)
	return command
}

func newDesktopClickCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	var button int
	command := desktopAction(globalFlags, &cobra.Command{
		Use:   "click <workspace-name> <x> <y>",
		Short: "Click at a point on the screen",
		Args:  cobra.ExactArgs(3),
	}, func(ctx context.Context, client *desktopclient.Client, args []string) error {
		x, xErr := strconv.Atoi(args[0])
		y, yErr := strconv.Atoi(args[1])
		if xErr != nil || yErr != nil {
			return fmt.Errorf("x and y must be whole numbers, got %q and %q", args[0], args[1])
		}
		return client.Click(ctx, x, y, button)
	})
	command.Flags().IntVar(&button, "button", 1, "Mouse button: 1 left, 2 middle, 3 right")
	return command
}

func newDesktopTypeCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return desktopAction(globalFlags, &cobra.Command{
		Use:   "type <workspace-name> <text>",
		Short: "Type text",
		Args:  cobra.ExactArgs(2),
	}, func(ctx context.Context, client *desktopclient.Client, args []string) error {
		return client.Type(ctx, args[0])
	})
}

func newDesktopKeyCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return desktopAction(globalFlags, &cobra.Command{
		Use:   "key <workspace-name> <keys>...",
		Short: "Press keys, such as Return or ctrl+l",
		Args:  cobra.MinimumNArgs(2),
	}, func(ctx context.Context, client *desktopclient.Client, args []string) error {
		return client.Key(ctx, args...)
	})
}
