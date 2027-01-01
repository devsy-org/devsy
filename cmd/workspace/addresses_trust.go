package workspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/localca"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/workspaceaddress"
	"github.com/spf13/cobra"
)

type trustStatus struct {
	Trusted     bool   `json:"trusted"`
	Certificate string `json:"certificate,omitempty"`
}

type trustCmd struct {
	*flags.GlobalFlags
	check bool
}

func newTrustCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &trustCmd{GlobalFlags: globalFlags}
	command := &cobra.Command{
		Use:   "trust",
		Short: "Serve workspace addresses over HTTPS on this computer",
		Long: "Create a certificate authority for .localhost names and have this computer " +
			"trust it, so that workspace addresses can use HTTPS.",
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			if cmd.check {
				return cmd.status(cobraCmd.OutOrStdout())
			}
			return trustAddresses(cobraCmd.Context(), cobraCmd.OutOrStdout())
		},
	}
	command.Flags().BoolVar(&cmd.check, "check", false, "Only report whether HTTPS is set up")
	return command
}

func newUntrustCmd(*flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "untrust",
		Short: "Stop trusting the certificate authority and go back to HTTP addresses",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return untrustAddresses(cobraCmd.Context(), cobraCmd.OutOrStdout())
		},
	}
}

func authorityStore() (localca.Store, localca.System, error) {
	registry, err := workspaceaddress.Open()
	if err != nil {
		return localca.Store{}, localca.System{}, err
	}
	system, err := localca.CurrentSystem()
	return registry.Authority(), system, err
}

func (cmd *trustCmd) status(out io.Writer) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	store, _, err := authorityStore()
	if err != nil {
		return err
	}
	status := trustStatus{Trusted: store.Trusted()}
	if authority, err := store.Load(); err == nil {
		status.Certificate = authority.Path()
	}
	if mode == output.ModeJSON {
		return json.NewEncoder(out).Encode(status)
	}
	message := "Workspace addresses use HTTP. To use HTTPS: devsy workspace addresses trust"
	if status.Trusted {
		message = "Workspace addresses use HTTPS."
	}
	_, err = fmt.Fprintln(out, message)
	return err
}

func trustAddresses(ctx context.Context, out io.Writer) error {
	store, system, err := authorityStore()
	if err != nil {
		return err
	}
	authority, err := store.Ensure()
	if err != nil {
		return err
	}
	stores, err := system.Install(ctx, authority)
	if err != nil {
		return fmt.Errorf("trust the certificate authority: %w", err)
	}
	if err := store.MarkTrusted(); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(out, "Added %q to:\n", authority.Name())
	for _, name := range stores {
		_, _ = fmt.Fprintf(out, "  %s\n", name)
	}
	_, _ = fmt.Fprintf(out, "Workspace addresses now use HTTPS. "+
		"Restart your browser if it is open.\nCertificate: %s\n", authority.Path())
	if os.Getenv("WSL_DISTRO_NAME") != "" {
		_, _ = fmt.Fprintln(out, "Browsers on Windows do not use this. "+
			"Import the certificate into Windows to use HTTPS there.")
	}
	return nil
}

func untrustAddresses(ctx context.Context, out io.Writer) error {
	store, system, err := authorityStore()
	if err != nil {
		return err
	}
	authority, err := store.Load()
	if errors.Is(err, localca.ErrNone) {
		_, err = fmt.Fprintln(out, "Workspace addresses already use HTTP.")
		return err
	}
	if err != nil {
		return err
	}
	if err := system.Uninstall(ctx, authority); err != nil {
		return fmt.Errorf("remove trust in the certificate authority: %w", err)
	}
	if err := store.Remove(); err != nil {
		return err
	}
	_, err = fmt.Fprintln(out, "Removed the certificate authority. Workspace addresses use HTTP.")
	return err
}
