package cmdinternal

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/inworkspace"
	"github.com/devsy-org/devsy/cmd/limitproxy"
	"github.com/devsy-org/devsy/cmd/vsockforward"
	"github.com/spf13/cobra"
)

// NewInternalCmd is the hidden parent for plumbing commands invoked by other
// processes (the daemon, the desktop app, container init scripts), not part of
// the user-facing CLI contract.
func NewInternalCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:    "internal",
		Short:  "internal commands",
		Hidden: true,
	}
	cmd.AddCommand(NewAgentCmd(globalFlags))
	cmd.AddCommand(NewRuntimeSupervisorCmd())
	cmd.AddCommand(NewEgressProxyCmd())
	cmd.AddCommand(limitproxy.NewCommand())
	cmd.AddCommand(vsockforward.NewCommand())
	cmd.AddCommand(NewEgressProbeCmd())
	cmd.AddCommand(NewPoolEventsRelayCmd())
	cmd.AddCommand(NewProviderShellCmd())
	cmd.AddCommand(NewDaemonLocalCmd(globalFlags))
	cmd.AddCommand(NewLogsDaemonCmd(globalFlags))
	cmd.AddCommand(NewRunUserCommandsCmd(globalFlags))
	cmd.AddCommand(NewRunUserCommandsCmdAlias(globalFlags))
	cmd.AddCommand(NewAddressRouterCmd())

	// Utility plumbing commands. The agentPreRunE hook is attached per-command
	// (not on the `internal` parent) so the daemon-local/logs-daemon/
	// run-user-commands children keep inheriting the root command's
	// PersistentPreRunE instead.
	preRun := inworkspace.PreRunE(globalFlags)
	withPreRun := func(c *cobra.Command) *cobra.Command {
		c.PersistentPreRunE = preRun
		return c
	}
	cmd.AddCommand(withPreRun(NewHTTPCmd(globalFlags)))
	cmd.AddCommand(withPreRun(NewJSONCmd(globalFlags)))
	cmd.AddCommand(withPreRun(NewStringsCmd(globalFlags)))
	cmd.AddCommand(withPreRun(NewGetWorkspaceNameCmd(globalFlags)))
	cmd.AddCommand(withPreRun(NewGetWorkspaceUIDCmd(globalFlags)))
	cmd.AddCommand(withPreRun(NewGetWorkspaceConfigCommand(globalFlags)))
	cmd.AddCommand(withPreRun(NewGetProviderNameCmd(globalFlags)))
	cmd.AddCommand(withPreRun(NewCheckProviderUpdateCmd(globalFlags)))
	cmd.AddCommand(withPreRun(NewGetImageCmd(globalFlags)))
	cmd.AddCommand(withPreRun(NewGetImagePlatformsCmd(globalFlags)))
	cmd.AddCommand(withPreRun(NewBrowserTunnelCmd(globalFlags)))

	inworkspace.AddInternalCommands(cmd, globalFlags)

	return cmd
}
