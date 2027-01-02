package cmd

import (
	"errors"
	"fmt"
	"os"

	activitycmd "github.com/devsy-org/devsy/cmd/activity"
	agentcmd "github.com/devsy-org/devsy/cmd/agent"
	"github.com/devsy-org/devsy/cmd/batch"
	"github.com/devsy-org/devsy/cmd/branch"
	"github.com/devsy-org/devsy/cmd/certificate"
	"github.com/devsy-org/devsy/cmd/ci"
	"github.com/devsy-org/devsy/cmd/cliruntime"
	"github.com/devsy-org/devsy/cmd/completion"
	cliconfig "github.com/devsy-org/devsy/cmd/config"
	"github.com/devsy-org/devsy/cmd/container"
	"github.com/devsy-org/devsy/cmd/context"
	envcmd "github.com/devsy-org/devsy/cmd/env"
	"github.com/devsy-org/devsy/cmd/feature"
	"github.com/devsy-org/devsy/cmd/flags"
	gatewaycmd "github.com/devsy-org/devsy/cmd/gateway"
	"github.com/devsy-org/devsy/cmd/ide"
	cmdinternal "github.com/devsy-org/devsy/cmd/internal"
	isolationcmd "github.com/devsy-org/devsy/cmd/isolation"
	"github.com/devsy-org/devsy/cmd/login"
	"github.com/devsy-org/devsy/cmd/logout"
	"github.com/devsy-org/devsy/cmd/machine"
	"github.com/devsy-org/devsy/cmd/mcp"
	"github.com/devsy-org/devsy/cmd/migrate"
	poolcmd "github.com/devsy-org/devsy/cmd/pool"
	"github.com/devsy-org/devsy/cmd/provider"
	"github.com/devsy-org/devsy/cmd/repro"
	secretscmd "github.com/devsy-org/devsy/cmd/secrets"
	snapshotcmd "github.com/devsy-org/devsy/cmd/snapshot"
	supportcmd "github.com/devsy-org/devsy/cmd/support"
	"github.com/devsy-org/devsy/cmd/template"
	trustcmd "github.com/devsy-org/devsy/cmd/trust"
	"github.com/devsy-org/devsy/cmd/update"
	wsCmdPkg "github.com/devsy-org/devsy/cmd/workspace"
	"github.com/devsy-org/devsy/internal/clihelp"
	"github.com/devsy-org/devsy/internal/exitcode"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/flatpak"
	"github.com/devsy-org/devsy/internal/pool/probe"
	"github.com/devsy-org/devsy/internal/version"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
)

const (
	rootLong = "Start devcontainer workspaces, run agents, and review what they changed. " +
		"Workspaces can run on Docker, Kubernetes, cloud providers, and SSH hosts."

	rootExample = `- Start a workspace from the current directory:

    $ devsy workspace up .

- Find a task and review its changes before deciding:

    $ devsy agent status
    $ devsy agent review my-workspace fix-login`
)

const comparisonRemapPath = "devsy agent compare remap-provider"

func rootPathManager(target *cobra.Command, home string) config.PathManager {
	if target.CommandPath() == comparisonRemapPath ||
		(target.Name() == "up" && cliruntime.TopLevelCommand(target) == "pool") {
		return config.NewReadOnlyPathManagerForHome(home)
	}
	return config.DefaultPathManager()
}

func Execute() {
	cliruntime.Execute(program())
}

func run() int {
	return cliruntime.Run(program())
}

func program() cliruntime.Program {
	return cliruntime.Program{
		Build:       BuildRoot,
		PathManager: rootPathManager,
		Hint:        hintWorkspaceCommand,
		Standalone: func(root, target *cobra.Command) (int, bool) {
			if !isEgressProbe(target) {
				return 0, false
			}
			return runEgressProbeCLI(root), true
		},
		HostReexec: flatpak.ReexecOnHost,
	}
}

// The workspace probe has no config and uses a plain stderr usage message.
func isEgressProbe(target *cobra.Command) bool {
	return target.Name() == probe.CommandName &&
		cliruntime.TopLevelCommand(target) == cliruntime.InternalCommand
}

func runEgressProbeCLI(root *cobra.Command) int {
	switch err := root.Execute(); {
	case err == nil:
		return exitcode.Success
	case errors.Is(err, cmdinternal.ErrEgressProbeArgs):
		_, _ = fmt.Fprintln(root.ErrOrStderr(), cmdinternal.ErrEgressProbeArgs)
		return 2
	default:
		_, _ = fmt.Fprintln(root.ErrOrStderr(), "egress probe could not write a report")
		return exitcode.Failure
	}
}

// BuildRoot constructs the root command and returns it alongside the parsed
// global flags struct so callers (Execute, tests) can inspect parsed state
// without reaching for package-level mutable state.
func BuildRoot() (*cobra.Command, *flags.GlobalFlags) {
	wireHostLibraries()
	rootCmd := &cobra.Command{
		Use:     config.BinaryName,
		Short:   "Devsy",
		Long:    rootLong,
		Example: rootExample,
		Version: version.GetVersion(),

		SilenceUsage:  true,
		SilenceErrors: true,
	}
	rootCmd.SetVersionTemplate("{{.Version}}\n")
	rootCmd.SetFlagErrorFunc(retiredFlagError)
	clihelp.Install(rootCmd)
	persistentFlags := rootCmd.PersistentFlags()
	globalFlags := flags.DefineGlobalFlags(persistentFlags)
	flags.BindGlobalEnv(persistentFlags)
	_ = completion.RegisterFlagCompletionFuns(rootCmd, globalFlags)

	rootCmd.PersistentPreRunE = func(cobraCmd *cobra.Command, _ []string) error {
		return rootPreRun(cobraCmd, globalFlags)
	}
	rootCmd.PersistentPostRunE = func(_ *cobra.Command, _ []string) error {
		if globalFlags.DevsyHome != "" {
			_ = os.Unsetenv(config.EnvHome)
		}
		return nil
	}

	registerSubcommands(rootCmd, globalFlags)
	addRetiredCommands(rootCmd)
	rootCmd.InitDefaultCompletionCmd()
	rejectUnknownSubcommands(rootCmd)

	return rootCmd, globalFlags
}

func registerSubcommands(rootCmd *cobra.Command, globalFlags *flags.GlobalFlags) {
	rootCmd.AddCommand(
		activitycmd.NewActivityCmd(globalFlags),
		agentcmd.NewAgentCmd(globalFlags),
		agentcmd.NewInboxCmd(globalFlags),
		batch.NewBatchCmd(globalFlags),
		branch.NewBranchCmd(globalFlags),
		certificate.NewCertificateCmd(globalFlags),
		ci.NewCICmd(globalFlags),
		repro.NewReproCmd(globalFlags),
		cliconfig.NewConfigCmd(globalFlags),
		container.NewContainerCmd(globalFlags, rootCmd.PersistentPreRunE),
		context.NewContextCmd(globalFlags),
		envcmd.NewEnvCmd(globalFlags),
		feature.NewFeatureCmd(globalFlags),
		gatewaycmd.NewGatewayCmd(globalFlags),
		ide.NewIDECmd(globalFlags),
		isolationcmd.NewIsolationCmd(globalFlags),
		login.NewLoginCmd(),
		logout.NewLogoutCmd(),
		machine.NewMachineCmd(globalFlags),
		mcp.NewMCPCmd(globalFlags),
		migrate.NewMigrateCmd(globalFlags),
		poolcmd.NewPoolCmd(globalFlags),
		provider.NewProviderCmd(globalFlags),
		secretscmd.NewSecretsCmd(globalFlags),
		snapshotcmd.NewSnapshotCmd(globalFlags),
		supportcmd.NewSupportCmd(globalFlags),
		template.NewTemplateCmd(globalFlags),
		trustcmd.NewTrustCmd(),
		update.NewUpdateCmd(),
		wsCmdPkg.NewWorkspaceCmd(globalFlags),
		cmdinternal.NewInternalCmd(globalFlags),
	)
}

func rootPreRun(
	cobraCmd *cobra.Command,
	globalFlags *flags.GlobalFlags,
) error {
	if err := cliruntime.ValidateGlobalFlags(globalFlags); err != nil {
		return err
	}
	if globalFlags.DevsyHome != "" {
		_ = os.Setenv(config.EnvHome, globalFlags.DevsyHome)
	}
	if globalFlags.NoHostCredentials {
		_ = os.Setenv(config.EnvNoHostCredentials, config.BoolTrue)
	}
	if config.HostCredentialsDisabled() {
		if err := dropCredentialFlags(cobraCmd); err != nil {
			return err
		}
	}
	pm := rootPathManager(cobraCmd, globalFlags.DevsyHome)
	if err := checkPendingContextDeletion(cobraCmd, pm); err != nil {
		return err
	}
	cobraCmd.SilenceUsage = true
	cliruntime.PreRun(cobraCmd, globalFlags, pm)
	if cobraCmd.CommandPath() != comparisonRemapPath {
		repairSSHConfigs()
	}
	return nil
}

func dropCredentialFlags(cobraCmd *cobra.Command) error {
	for name, value := range map[string]string{
		names.SSHGPGForwarding: config.BoolFalse,
		names.GitSSHSigningKey: "",
	} {
		if flag := cobraCmd.Flags().Lookup(name); flag != nil {
			if err := flag.Value.Set(value); err != nil {
				return fmt.Errorf("clear --%s: %w", name, err)
			}
		}
	}
	return nil
}

// checkPendingContextDeletion blocks commands until a crashed deletion is
// resumed, because its stores are only partially cleaned. It reads only
// recovery metadata; the matching delete command validates and resumes under
// the config lock.
func checkPendingContextDeletion(cobraCmd *cobra.Command, pm config.PathManager) error {
	parent := cobraCmd.Parent()
	isContextDelete := cobraCmd.Name() == "delete" && parent != nil &&
		parent.Name() == "context"
	if isContextDelete {
		return nil
	}
	return config.CheckPendingContextDeletionWithPathManager(pm)
}
