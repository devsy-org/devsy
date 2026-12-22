package cmd

import (
	gocontext "context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/cmd/ci"
	"github.com/devsy-org/devsy/cmd/completion"
	cliconfig "github.com/devsy-org/devsy/cmd/config"
	"github.com/devsy-org/devsy/cmd/container"
	"github.com/devsy-org/devsy/cmd/context"
	"github.com/devsy-org/devsy/cmd/dependency"
	envcmd "github.com/devsy-org/devsy/cmd/env"
	"github.com/devsy-org/devsy/cmd/feature"
	"github.com/devsy-org/devsy/cmd/flags"
	gatewaycmd "github.com/devsy-org/devsy/cmd/gateway"
	"github.com/devsy-org/devsy/cmd/ide"
	cmdinternal "github.com/devsy-org/devsy/cmd/internal"
	"github.com/devsy-org/devsy/cmd/login"
	"github.com/devsy-org/devsy/cmd/logout"
	"github.com/devsy-org/devsy/cmd/machine"
	"github.com/devsy-org/devsy/cmd/mcp"
	"github.com/devsy-org/devsy/cmd/platform"
	poolcmd "github.com/devsy-org/devsy/cmd/pool"
	"github.com/devsy-org/devsy/cmd/provider"
	secretscmd "github.com/devsy-org/devsy/cmd/secrets"
	snapshotcmd "github.com/devsy-org/devsy/cmd/snapshot"
	"github.com/devsy-org/devsy/cmd/template"
	"github.com/devsy-org/devsy/cmd/update"
	wsCmdPkg "github.com/devsy-org/devsy/cmd/workspace"
	"github.com/devsy-org/devsy/pkg/clierr"
	"github.com/devsy-org/devsy/pkg/clihelp"
	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/exitcode"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/devsy-org/devsy/pkg/flatpak"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/pool/probe"
	"github.com/devsy-org/devsy/pkg/secrets"
	"github.com/devsy-org/devsy/pkg/telemetry"
	"github.com/devsy-org/devsy/pkg/version"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/go-logr/logr"
	"github.com/spf13/cobra"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
	"k8s.io/klog/v2"
)

const (
	logFormatAuto   = "auto"
	logFormatJSON   = "json"
	logFormatLogfmt = "logfmt"
	logFormatText   = "text"
	logFormatPlain  = "plain"

	flagLogFormat = "--" + names.LogFormat

	internalCommand = "internal"

	rootLong = "Devsy - standardized development workspaces built on devcontainers, " +
		"running on Docker, Kubernetes, cloud providers, and SSH remote hosts."

	rootExample = `- Start a workspace from the current directory:

    $ devsy workspace up .

- Open an SSH session to a workspace:

    $ devsy workspace ssh my-workspace

- Configure a provider:

    $ devsy provider add docker`
)

// platformEnabled keeps the platform command tree off until DEVSY_PLATFORM_ENABLED=true;
// the feature is not ready for general use.
func platformEnabled() bool {
	return config.IsPlatformEnabled()
}

// isMachineLogFormat reports whether the configured --log-format mode produces
// a structured, machine-parseable stream (json or logfmt). Callers use this to
// suppress decorative human-readable affordances that would corrupt the stream.
func isMachineLogFormat(format string) bool {
	return format == logFormatJSON || format == logFormatLogfmt
}

// validLogFormats lists the --log-format values; plain is an alias for text.
var validLogFormats = []string{
	logFormatAuto, logFormatText, logFormatPlain, logFormatJSON, logFormatLogfmt,
}

func validateLogFormat(format string) error {
	if format == "" || slices.Contains(validLogFormats, format) {
		return nil
	}
	return fmt.Errorf(
		"invalid log format %q, expected one of: %s",
		format,
		strings.Join(validLogFormats, ", "),
	)
}

// logFormatFromArgs reads --log-format before cobra parses flags, because the
// output mode is needed to render flag errors. The environment variable wins
// only when the flag is absent.
func logFormatFromArgs(args []string) string {
	for i, arg := range args {
		if val, ok := strings.CutPrefix(arg, flagLogFormat+"="); ok {
			return val
		}
		if arg == flagLogFormat && i+1 < len(args) {
			return args[i+1]
		}
	}
	return os.Getenv(config.EnvLogFormat)
}

func rootPathManager(target *cobra.Command, home string) config.PathManager {
	if target.Name() == "up" && topLevelCommand(target) == "pool" {
		return config.NewReadOnlyPathManagerForHome(home)
	}
	return config.DefaultPathManager()
}

func defaultLogLevel(pm config.PathManager, globalFlags *flags.GlobalFlags) string {
	devsyConfig, err := config.LoadConfigWithPathManager(
		pm,
		globalFlags.Context,
		globalFlags.Provider,
	)
	if err != nil {
		return log.DefaultLevel
	}
	if level := devsyConfig.ContextOption(config.ContextOptionLogLevel); level != "" {
		return level
	}
	return log.DefaultLevel
}

func validateLogLevel(level string) error {
	if level == "" {
		return nil
	}
	if _, ok := log.LevelFromString(level); !ok {
		return fmt.Errorf(
			"invalid log level %q, expected one of: %s",
			level,
			strings.Join(log.ValidLevels(), ", "),
		)
	}
	return nil
}

func isMachineConsumer(logFormat string, isInternal bool) bool {
	switch {
	case isInternal:
		return true
	case os.Getenv(config.EnvUI) == config.BoolTrue:
		return true
	case logFormat != "" && logFormat != logFormatAuto:
		return isMachineLogFormat(logFormat)
	default:
		return !term.IsTerminal(int(os.Stderr.Fd())) //nolint:gosec // fd fits in int
	}
}

func Execute() {
	command.MarkInheritedFDsCloseOnExec()
	os.Exit(run())
}

func run() (code int) {
	machineMode := false
	collector := telemetry.FromContext(gocontext.Background()) // noop until BootstrapCLI
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("panic: %v\n%s", r, debug.Stack())
			panicErr := clierr.NewPanic(r)
			collector.RecordCLI(panicErr)
			code = exitCodeForError(panicErr, machineMode)
		}
		collector.Flush()
	}()

	if passiveCode, handled := runPassiveCLI(os.Args[1:]); handled {
		return passiveCode
	}
	rootCmd, globalFlags := BuildRoot()
	target := resolveTarget(rootCmd)
	if isEgressProbe(target) {
		return runEgressProbeCLI(rootCmd)
	}
	collector = telemetry.BootstrapCLI(target)
	rootCmd.SetContext(telemetry.WithCollector(gocontext.Background(), collector))

	isInternal := topLevelCommand(target) == internalCommand
	machineMode = configureOutput(rootCmd, globalFlags, isInternal)

	if !isInternal {
		if shouldExit, err := flatpak.ReexecOnHost(); err != nil {
			collector.RecordCLI(err)
			return exitCodeForError(err, machineMode)
		} else if shouldExit {
			return 0
		}
	}

	err := rootCmd.Execute()
	if devsyConfig, cfgErr := config.LoadConfigWithPathManager(
		rootPathManager(target, globalFlags.DevsyHome),
		globalFlags.Context,
		globalFlags.Provider,
	); cfgErr == nil {
		collector = telemetry.ApplyCLIConfig(devsyConfig, collector)
	}

	collector.RecordCLI(err)
	if err != nil {
		return exitCodeForError(err, machineMode)
	}
	return 0
}

// The workspace probe has no config and uses a plain stderr usage message.
func isEgressProbe(target *cobra.Command) bool {
	return target.Name() == probe.CommandName && topLevelCommand(target) == internalCommand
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

func resolveTarget(rootCmd *cobra.Command) *cobra.Command {
	if found, _, err := rootCmd.Find(os.Args[1:]); err == nil && found != nil {
		return found
	}
	return rootCmd
}

func configureOutput(
	rootCmd *cobra.Command,
	globalFlags *flags.GlobalFlags,
	isInternal bool,
) bool {
	logFormat := logFormatFromArgs(os.Args[1:])
	machineMode := isMachineConsumer(logFormat, isInternal)
	rootCmd.SilenceErrors = true
	rootCmd.SilenceUsage = machineMode

	log.Init(log.Config{
		Level: globalFlags.LogLevel,
		DefaultLevel: defaultLogLevel(
			rootPathManager(resolveTarget(rootCmd), globalFlags.DevsyHome),
			globalFlags,
		),
		Format:   resolveLogFormat(logFormat, machineMode),
		Redactor: secrets.NewEnvironmentRedactor(os.Environ()),
	})
	return machineMode
}

func topLevelCommand(cmd *cobra.Command) string {
	if cmd == nil {
		return ""
	}
	for cmd.HasParent() {
		if !cmd.Parent().HasParent() {
			return cmd.Name()
		}
		cmd = cmd.Parent()
	}
	return ""
}

func exitCodeForError(err error, machineMode bool) int {
	if err == nil {
		return exitcode.Success
	}

	if code, ok := unsafeOutputExitCode(err); ok {
		return code
	}
	cliErr := clierr.Classify(err)

	// Stay transparent for unclassified child-process exits (e.g. `devsy ssh -- cmd`).
	if cliErr.Code == clierr.CodeUnknown {
		if code, ok := passthroughExitCode(err, machineMode); ok {
			return code
		}
	}

	renderCLIError(cliErr, machineMode)
	if errors.Is(err, workspace.ErrWorkspaceNotFound) {
		return exitcode.Retryable
	}
	if cliErr.Code == clierr.CodeBuildFailedRecoverable {
		return exitcode.BuildFailedRecoverable
	}
	if cliErr.Code == clierr.CodeWorkspaceNotRunning {
		return exitcode.WorkspaceNotRunning
	}
	return exitcode.Failure
}

func unsafeOutputExitCode(err error) (int, bool) {
	unsafe, ok := errors.AsType[interface {
		error
		SkipFinalStatus() bool
	}](err)
	if !ok || !unsafe.SkipFinalStatus() {
		return 0, false
	}
	if commandExit, ok := errors.AsType[*workspace.CommandExitError](err); ok {
		return commandExit.Code, true
	}
	return exitcode.Failure, true
}

func commandExitCode(commandExit *workspace.CommandExitError, machineMode bool) int {
	if machineMode || commandExit.Cause != nil {
		renderCLIError(clierr.Classify(commandExit), machineMode)
	}
	return commandExit.Code
}

func passthroughExitCode(err error, machineMode bool) (int, bool) {
	if commandExit, ok := errors.AsType[*workspace.CommandExitError](err); ok {
		return commandExitCode(commandExit, machineMode), true
	}
	if sshExitErr, ok := errors.AsType[*ssh.ExitError](err); ok {
		if machineMode {
			renderCLIError(
				clierr.Classify(fmt.Errorf(
					"SSH command failed with exit code %d",
					sshExitErr.ExitStatus(),
				)),
				true,
			)
		}
		return sshExitErr.ExitStatus(), true
	}
	if execExitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		if machineMode {
			renderCLIError(
				clierr.Classify(fmt.Errorf(
					"command failed with exit code %d",
					execExitErr.ExitCode(),
				)),
				true,
			)
		}
		return execExitErr.ExitCode(), true
	}
	return 0, false
}

func renderCLIError(cliErr *clierr.CLIError, machineMode bool) {
	if cliErr == nil {
		return
	}
	if machineMode {
		if err := devcconfig.WriteCLIErrorJSON(os.Stderr, cliErr); err != nil {
			log.Errorf("failed to write CLI error envelope: %v", err)
		}
		return
	}
	writeCLIErrorText(cliErr)
}

func writeCLIErrorText(cliErr *clierr.CLIError) {
	redactor := secrets.NewEnvironmentRedactor(os.Environ())
	fmt.Fprintf(os.Stderr, "Error: %s\n", redactor.Redact(cliErr.Message))
	if cliErr.Code != "" && cliErr.Code != clierr.CodeUnknown {
		fmt.Fprintf(os.Stderr, "Error code: %s\n", redactor.Redact(string(cliErr.Code)))
	}
	writeCLIErrorContext(cliErr.Context, redactor)
	if cliErr.Hint != "" {
		fmt.Fprintf(os.Stderr, "Try: %s\n", redactor.Redact(cliErr.Hint))
	}
}

func writeCLIErrorContext(errContext map[string]string, redactor *secrets.Redactor) {
	if len(errContext) == 0 {
		return
	}
	fmt.Fprintln(os.Stderr, "Context:")
	keys := make([]string, 0, len(errContext))
	for key := range errContext {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	for _, key := range keys {
		fmt.Fprintf(
			os.Stderr,
			"  %s: %s\n",
			redactor.Redact(key),
			redactor.Redact(errContext[key]),
		)
	}
}

// BuildRoot constructs the root command and returns it alongside the parsed
// global flags struct so callers (Execute, tests) can inspect parsed state
// without reaching for package-level mutable state.
func BuildRoot() (*cobra.Command, *flags.GlobalFlags) {
	return buildRoot(true)
}

func buildRoot(bindEnv bool) (*cobra.Command, *flags.GlobalFlags) {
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
	if bindEnv {
		flags.BindGlobalEnv(persistentFlags)
	} else {
		rootCmd.AddCommand(dependency.NewCommand(globalFlags))
		return rootCmd, globalFlags
	}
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

	return rootCmd, globalFlags
}

func registerSubcommands(rootCmd *cobra.Command, globalFlags *flags.GlobalFlags) {
	rootCmd.AddCommand(
		ci.NewCICmd(globalFlags),
		cliconfig.NewConfigCmd(globalFlags),
		container.NewContainerCmd(globalFlags, rootCmd.PersistentPreRunE),
		context.NewContextCmd(globalFlags),
		dependency.NewCommand(globalFlags),
		envcmd.NewEnvCmd(globalFlags),
		feature.NewFeatureCmd(globalFlags),
		gatewaycmd.NewGatewayCmd(globalFlags),
		ide.NewIDECmd(globalFlags),
		login.NewLoginCmd(),
		logout.NewLogoutCmd(),
		machine.NewMachineCmd(globalFlags),
		mcp.NewMCPCmd(globalFlags),
		poolcmd.NewPoolCmd(globalFlags),
		provider.NewProviderCmd(globalFlags),
		secretscmd.NewSecretsCmd(globalFlags),
		snapshotcmd.NewSnapshotCmd(globalFlags),
		template.NewTemplateCmd(globalFlags),
		update.NewUpdateCmd(),
		wsCmdPkg.NewWorkspaceCmd(globalFlags),
		cmdinternal.NewInternalCmd(globalFlags),
	)
	if platformEnabled() {
		rootCmd.AddCommand(platform.NewPlatformCmd(globalFlags))
	}
}

func rootPreRun(
	cobraCmd *cobra.Command,
	globalFlags *flags.GlobalFlags,
) error {
	if err := validateLogLevel(globalFlags.LogLevel); err != nil {
		return err
	}
	if err := validateLogFormat(globalFlags.LogFormat); err != nil {
		return err
	}
	if globalFlags.DevsyHome != "" {
		_ = os.Setenv(config.EnvHome, globalFlags.DevsyHome)
	}
	pm := rootPathManager(cobraCmd, globalFlags.DevsyHome)
	if err := checkPendingContextDeletion(cobraCmd, pm); err != nil {
		return err
	}
	cobraCmd.SilenceUsage = true

	log.Init(log.Config{
		Level:        globalFlags.LogLevel,
		DefaultLevel: defaultLogLevel(pm, globalFlags),
		Format: resolveLogFormat(
			globalFlags.LogFormat,
			isMachineConsumer(
				globalFlags.LogFormat,
				topLevelCommand(cobraCmd) == internalCommand,
			),
		),
		Redactor: secrets.NewEnvironmentRedactor(os.Environ()),
	})
	klog.SetLogger(logr.New(log.LogrSink()))

	devsyConfig, err := config.LoadConfigWithPathManager(
		pm,
		globalFlags.Context,
		globalFlags.Provider,
	)
	if err == nil {
		current := telemetry.FromContext(cobraCmd.Context())
		cobraCmd.SetContext(telemetry.WithCollector(
			cobraCmd.Context(),
			telemetry.ApplyCLIConfig(devsyConfig, current),
		))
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

// resolveLogFormat turns auto into json for machine consumers and text
// otherwise. An explicit format passes through, with plain mapped to text.
func resolveLogFormat(logFormat string, machineMode bool) string {
	switch logFormat {
	case "", logFormatAuto:
		if machineMode {
			return logFormatJSON
		}
		return logFormatText
	case logFormatPlain:
		return logFormatText
	default:
		return logFormat
	}
}
