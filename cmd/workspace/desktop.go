package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"strings"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/desktop"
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
	record, address, err := findDesktopWorkspace(ctx, cmd.GlobalFlags, selector)
	if err != nil {
		return result, err
	}
	password, err := runInDesktopWorkspace(ctx, record, `cat "`+desktop.PasswordFile+`"`)
	if err != nil {
		return result, noDesktopError(record.Workspace, err)
	}
	result.Workspace = record.Workspace
	result.URL, err = desktopURL(address.URL, strings.TrimSpace(string(password)))
	return result, err
}

func findDesktopWorkspace(
	ctx context.Context,
	globalFlags *flags.GlobalFlags,
	selector string,
) (workspaceaddress.Record, workspaceaddress.Address, error) {
	var record workspaceaddress.Record
	var address workspaceaddress.Address
	addresses := &addressesCmd{GlobalFlags: globalFlags}
	all, err := addresses.addresses(ctx)
	if err != nil {
		return record, address, err
	}
	found := selectAddresses(all, selector)
	if len(found) == 0 {
		return record, address, fmt.Errorf(
			"%w: %q has no address, start it with 'devsy workspace up %s --desktop'",
			clierr.ErrWorkspaceNotRunning, selector, selector)
	}
	address = found[0]
	registry, err := workspaceaddress.Open()
	if err != nil {
		return record, address, err
	}
	records, err := registry.List()
	if err != nil {
		return record, address, err
	}
	for _, candidate := range records {
		if candidate.Workspace == address.Workspace && candidate.Context == address.Context {
			return candidate, address, nil
		}
	}
	return record, address, fmt.Errorf("%w: %q has no address",
		clierr.ErrWorkspaceNotRunning, selector)
}

func runInDesktopWorkspace(
	ctx context.Context,
	record workspaceaddress.Record,
	command string,
) ([]byte, error) {
	conn, err := workspaceaddress.ConnectSSH(ctx, record, workspaceaddress.Heartbeat)
	if err != nil {
		return nil, err
	}
	defer func() { _ = conn.Close() }()
	return conn.Output(command)
}

func noDesktopError(workspace string, err error) error {
	return fmt.Errorf(
		"no desktop in %q, add one with 'devsy workspace up %s --desktop --recreate': %w",
		workspace, workspace, err)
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
