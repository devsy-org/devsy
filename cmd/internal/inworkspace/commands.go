package inworkspace

import (
	"os"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/agentcontainer"
	"github.com/devsy-org/devsy/internal/envfile"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/spf13/cobra"
)

func AddAgentCommands(agentCmd *cobra.Command, globalFlags *flags.GlobalFlags) {
	agentCmd.AddCommand(agentcontainer.NewContainerCmd(globalFlags))
	agentCmd.AddCommand(NewGitCredentialsCmd(globalFlags))
	agentCmd.AddCommand(NewGitSSHSignatureCmd(globalFlags))
	agentCmd.AddCommand(NewGitSSHSignatureHelperCmd(globalFlags))
	agentCmd.AddCommand(NewDockerCredentialsCmd(globalFlags))
}

func AddWorkspaceCommands(workspaceCmd *cobra.Command, globalFlags *flags.GlobalFlags) {
	workspaceCmd.AddCommand(NewInstallDotfilesCmd(globalFlags))
	workspaceCmd.AddCommand(NewSetupGPGCmd(globalFlags))
}

func AddInternalCommands(internalCmd *cobra.Command, globalFlags *flags.GlobalFlags) {
	internalCmd.AddCommand(NewGHCmd())
	internalCmd.AddCommand(NewGHBackendCmd())
	internalCmd.AddCommand(NewTerminalCmd())

	preRun := PreRunE(globalFlags)
	for _, c := range []*cobra.Command{
		NewSSHServerCmd(globalFlags),
		NewSSHClientCmd(),
		NewShellCmd(),
		NewSSHGitCloneCmd(),
		NewFleetServerCmd(globalFlags),
		NewDockerCredentialsHelperCmd(globalFlags),
		NewWidenSharedFileCmd(globalFlags),
		NewInstallGHWrapperCmd(),
		NewAgentTaskCmd(),
	} {
		c.PersistentPreRunE = preRun
		internalCmd.AddCommand(c)
	}
}

func PreRunE(globalFlags *flags.GlobalFlags) func(*cobra.Command, []string) error {
	return func(cobraCmd *cobra.Command, _ []string) error {
		if err := log.ValidateLevel(globalFlags.LogLevel); err != nil {
			return err
		}
		if err := log.ValidateFormat(globalFlags.LogFormat); err != nil {
			return err
		}
		root := cobraCmd
		for root.Parent() != nil {
			root = root.Parent()
		}
		if root.Annotations == nil {
			root.Annotations = map[string]string{}
		}
		root.Annotations[config.AgentExecutedAnnotation] = "true"

		log.Init(log.Config{
			Level:  globalFlags.LogLevel,
			Format: "json",
		})

		if globalFlags.DevsyHome != "" {
			_ = os.Setenv(config.EnvHome, globalFlags.DevsyHome)
		}

		envfile.Apply()
		return nil
	}
}
