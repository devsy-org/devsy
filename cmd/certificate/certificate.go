package certificate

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

type status struct {
	Trusted     bool   `json:"trusted"`
	Certificate string `json:"certificate,omitempty"`
}

func NewCertificateCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	command := &cobra.Command{
		Use:   "certificate",
		Short: "Manage HTTPS for workspace addresses",
		Long: "Devsy can create a certificate authority for .localhost names and have this " +
			"computer trust it, so that workspace addresses use HTTPS.",
	}
	command.AddCommand(newTrustCmd(), newUntrustCmd(), newStatusCmd(globalFlags))
	return command
}

func newTrustCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "trust",
		Short: "Trust the certificate authority and use HTTPS addresses",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return trust(cobraCmd.Context(), cobraCmd.OutOrStdout())
		},
	}
}

func newUntrustCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "untrust",
		Short: "Remove the certificate authority and go back to HTTP addresses",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return untrust(cobraCmd.Context(), cobraCmd.OutOrStdout())
		},
	}
}

func newStatusCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show whether workspace addresses use HTTPS",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			mode, err := output.ResolveMode(globalFlags.ResultFormat)
			if err != nil {
				return err
			}
			current, err := currentStatus()
			if err != nil {
				return err
			}
			if mode == output.ModeJSON {
				return json.NewEncoder(cobraCmd.OutOrStdout()).Encode(current)
			}
			_, err = fmt.Fprintln(cobraCmd.OutOrStdout(), current.message())
			return err
		},
	}
}

func authorityStore() (localca.Store, error) {
	registry, err := workspaceaddress.Open()
	if err != nil {
		return localca.Store{}, err
	}
	return registry.Authority(), nil
}

func lockedStore() (localca.Store, func(), error) {
	store, err := authorityStore()
	if err != nil {
		return store, nil, err
	}
	unlock, err := store.Lock()
	return store, unlock, err
}

func currentStatus() (status, error) {
	store, err := authorityStore()
	if err != nil {
		return status{}, err
	}
	current := status{Trusted: store.Trusted()}
	if authority, err := store.Load(); err == nil {
		current.Certificate = authority.Path()
	}
	return current, nil
}

func (s status) message() string {
	if s.Trusted {
		return "Workspace addresses use HTTPS."
	}
	return "Workspace addresses use HTTP. To use HTTPS: devsy certificate trust"
}

func trust(ctx context.Context, out io.Writer) error {
	store, unlock, err := lockedStore()
	if err != nil {
		return err
	}
	defer unlock()
	system, err := localca.CurrentSystem()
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

func untrust(ctx context.Context, out io.Writer) error {
	store, unlock, err := lockedStore()
	if err != nil {
		return err
	}
	defer unlock()
	authority, err := store.Load()
	if errors.Is(err, localca.ErrNone) {
		_, err = fmt.Fprintln(out, "Workspace addresses already use HTTP.")
		return err
	}
	if err != nil {
		return err
	}
	system, err := localca.CurrentSystem()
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
