package main

import (
	"os"

	"github.com/devsy-org/devsy/cmd/cliruntime"
	"github.com/devsy-org/devsy/cmd/container"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/inworkspace"
	"github.com/devsy-org/devsy/pkg/clihelp"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/version"
	"github.com/spf13/cobra"
)

func main() {
	cliruntime.Execute(cliruntime.Program{
		Build:       buildRoot,
		PathManager: cliruntime.DefaultPathManager,
	})
}

func buildRoot() (*cobra.Command, *flags.GlobalFlags) {
	rootCmd := &cobra.Command{
		Use:           config.BinaryName,
		Short:         "Devsy workspace agent",
		Version:       version.GetVersion(),
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	rootCmd.SetVersionTemplate("{{.Version}}\n")
	clihelp.Install(rootCmd)
	globalFlags := flags.DefineGlobalFlags(rootCmd.PersistentFlags())
	flags.BindGlobalEnv(rootCmd.PersistentFlags())
	rootCmd.PersistentPreRunE = func(cobraCmd *cobra.Command, _ []string) error {
		if err := cliruntime.ValidateGlobalFlags(globalFlags); err != nil {
			return err
		}
		if globalFlags.DevsyHome != "" {
			_ = os.Setenv(config.EnvHome, globalFlags.DevsyHome)
		}
		cliruntime.PreRun(cobraCmd, globalFlags, config.DefaultPathManager())
		return nil
	}

	internalCmd := &cobra.Command{
		Use:    cliruntime.InternalCommand,
		Short:  "internal commands",
		Hidden: true,
	}
	agentCmd := &cobra.Command{
		Use:               "agent",
		Short:             "Devsy Agent",
		Hidden:            true,
		PersistentPreRunE: inworkspace.PreRunE(globalFlags),
	}
	workspaceCmd := &cobra.Command{Use: "workspace", Short: "Workspace commands"}
	inworkspace.AddWorkspaceCommands(workspaceCmd, globalFlags)
	inworkspace.AddAgentCommands(agentCmd, globalFlags)
	agentCmd.AddCommand(workspaceCmd)
	inworkspace.AddInternalCommands(internalCmd, globalFlags)
	internalCmd.AddCommand(agentCmd)
	rootCmd.AddCommand(
		container.NewContainerCmd(globalFlags, rootCmd.PersistentPreRunE),
		internalCmd,
	)
	return rootCmd, globalFlags
}
