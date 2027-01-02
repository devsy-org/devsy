package main

import (
	"fmt"
	"os"

	"github.com/devsy-org/devsy/cmd/cliruntime"
	"github.com/devsy-org/devsy/cmd/container"
	"github.com/devsy-org/devsy/cmd/egressproxy"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/inworkspace"
	"github.com/devsy-org/devsy/cmd/vsockforward"
	"github.com/devsy-org/devsy/internal/clihelp"
	"github.com/devsy-org/devsy/internal/version"
	"github.com/devsy-org/devsy/pkg/config"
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
	internalCmd.AddCommand(egressproxy.NewCommand())
	internalCmd.AddCommand(vsockforward.NewCommand())
	internalCmd.AddCommand(agentCmd)
	rootCmd.AddCommand(
		container.NewContainerCmd(globalFlags, rootCmd.PersistentPreRunE),
		internalCmd,
	)
	for _, parent := range []*cobra.Command{rootCmd, internalCmd, agentCmd, workspaceCmd} {
		explainMissingCommands(parent)
	}
	return rootCmd, globalFlags
}

func explainMissingCommands(parent *cobra.Command) {
	parent.FParseErrWhitelist.UnknownFlags = true
	parent.Args = func(cmd *cobra.Command, args []string) error {
		if len(args) == 0 {
			return nil
		}
		return fmt.Errorf(
			"%q is not available inside a workspace; run it on the machine where Devsy is installed",
			cmd.CommandPath()+" "+args[0],
		)
	}
	parent.RunE = func(cmd *cobra.Command, _ []string) error {
		return cmd.Help()
	}
}
