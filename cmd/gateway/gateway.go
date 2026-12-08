// Package gateway implements `devsy gateway`, the owner commands for sharing
// existing workspaces over one SSH listener with named, revocable key grants.
package gateway

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/spf13/cobra"
)

// NewGatewayCmd creates the gateway command group.
func NewGatewayCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "gateway",
		Short: "Share workspaces over one SSH listener",
		Long: `Share existing workspaces over one SSH listener with named, revocable key grants.

This is connection access control, not a sandbox: a guest has the privileges
of the container account named in the grant, including sudo, a mounted Docker
socket or shared secrets if that account has them. Key grants only; there are
no passwords. A connection starts the existing workspace if it is stopped, but
never creates or rebuilds one. Revoke and disconnect close the SSH transport;
they do not stop processes a guest already started inside the container.`,
	}
	cmd.AddCommand(
		newConfigureCmd(globalFlags),
		newGrantCmd(globalFlags),
		newListCmd(globalFlags),
		newConfigCmd(globalFlags),
		newEnableCmd(globalFlags, true),
		newEnableCmd(globalFlags, false),
		newStartCmd(globalFlags),
		newServeCmd(globalFlags),
		newStatusCmd(globalFlags),
		newSessionsCmd(globalFlags),
		newDisconnectCmd(globalFlags),
		newRevokeCmd(globalFlags),
		newStopCmd(globalFlags),
	)

	validateFormatBeforeRun(cmd, globalFlags)

	return cmd
}

// validateFormatBeforeRun rejects an unsupported --result-format before any
// command changes state. Without it a mutating command could save a grant or
// flip access and only then fail to render its result. serve renders nothing.
func validateFormatBeforeRun(group *cobra.Command, globalFlags *flags.GlobalFlags) {
	b := base{globalFlags}
	for _, sub := range group.Commands() {
		if sub.Name() == serveName || sub.PreRunE != nil || sub.PreRun != nil {
			continue
		}
		sub.PreRunE = func(*cobra.Command, []string) error {
			_, err := b.mode()

			return err
		}
	}
}
