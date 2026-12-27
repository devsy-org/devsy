package cmdinternal

import (
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/agentworkspace"
	"github.com/devsy-org/devsy/cmd/internal/inworkspace"
	"github.com/spf13/cobra"
)

// NewAgentCmd is the hidden parent for commands that run inside a workspace or
// container, invoked by the daemon over the agent tunnel.
func NewAgentCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	agentCmd := &cobra.Command{
		Use:               "agent",
		Short:             "Devsy Agent",
		PersistentPreRunE: inworkspace.PreRunE(globalFlags),
		Hidden:            true,
	}

	agentCmd.AddCommand(agentworkspace.NewWorkspaceCmd(globalFlags))
	inworkspace.AddAgentCommands(agentCmd, globalFlags)
	agentCmd.AddCommand(NewDaemonCmd(globalFlags))
	agentCmd.AddCommand(NewDaemonDiagnosticsCmd(globalFlags))
	agentCmd.AddCommand(NewContainerTunnelCmd(globalFlags))
	agentCmd.AddCommand(NewInstallDockerCmd())
	return agentCmd
}
