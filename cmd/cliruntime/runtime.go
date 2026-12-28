package cliruntime

import (
	gocontext "context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime/debug"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/clilog"
	"github.com/devsy-org/devsy/internal/exitcode"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/go-logr/logr"
	"github.com/spf13/cobra"
	"golang.org/x/crypto/ssh"
	"golang.org/x/term"
	"k8s.io/klog/v2"
)

const (
	LogFormatAuto   = "auto"
	LogFormatJSON   = "json"
	LogFormatLogfmt = "logfmt"
	LogFormatText   = "text"
	LogFormatPlain  = "plain"

	FlagLogFormat = "--" + names.LogFormat
	FlagLogOutput = "--" + names.LogOutput

	InternalCommand = "internal"
)

type MachineMode bool

type PathManagerFunc func(target *cobra.Command, home string) config.PathManager

type Program struct {
	Build       func() (*cobra.Command, *flags.GlobalFlags)
	PathManager PathManagerFunc
	Standalone  func(root, target *cobra.Command) (code int, handled bool)
	HostReexec  func() (bool, error)
	Hint        func(root *cobra.Command, err error) error
}

func (p Program) standalone(root, target *cobra.Command) (int, bool) {
	if p.Standalone == nil {
		return 0, false
	}
	return p.Standalone(root, target)
}

func (p Program) hint(root *cobra.Command, err error) error {
	if p.Hint == nil {
		return err
	}
	return p.Hint(root, err)
}

func DefaultPathManager(*cobra.Command, string) config.PathManager {
	return config.DefaultPathManager()
}

func Execute(program Program) {
	command.MarkInheritedFDsCloseOnExec()
	os.Exit(Run(program))
}

var bootstrapCLI = telemetry.BootstrapCLI

func Run(program Program) (code int) {
	machineMode := MachineMode(false)
	collector := telemetry.FromContext(gocontext.Background()) // noop until BootstrapCLI
	record := func(err error) { collector.RecordCLI(err) }
	defer func() {
		if r := recover(); r != nil {
			log.Errorf("panic: %v\n%s", r, debug.Stack())
			panicErr := clierr.NewPanic(r)
			record(panicErr)
			code = ExitCodeForError(panicErr, machineMode)
		}
		collector.Flush()
	}()

	rootCmd, globalFlags := program.Build()
	target := ResolveTarget(rootCmd)
	if standaloneCode, handled := program.standalone(rootCmd, target); handled {
		return standaloneCode
	}
	collector = bootstrapCLI(target)
	record = func(err error) {
		collector = applyCLIConfig(program, target, globalFlags, collector)
		collector.RecordCLI(err)
	}
	rootCmd.SetContext(telemetry.WithCollector(gocontext.Background(), collector))

	isInternal := TopLevelCommand(target) == InternalCommand
	machineMode = MachineMode(
		ConfigureOutput(rootCmd, globalFlags, isInternal, program.PathManager),
	)

	if !isInternal && program.HostReexec != nil {
		if shouldExit, err := program.HostReexec(); err != nil {
			record(err)
			return ExitCodeForError(err, machineMode)
		} else if shouldExit {
			return 0
		}
	}

	var logFile *clilog.File
	if !isInternal {
		logFile = openLogFile(globalFlags.DevsyHome)
	}
	err := program.hint(rootCmd, rootCmd.Execute())
	recordFailure(logFile, target, err)
	record(err)
	return ExitCodeForError(err, machineMode)
}

func openLogFile(home string) *clilog.File {
	dataDir, err := config.NewReadOnlyPathManagerForHome(home).DataDir()
	if err != nil {
		log.Debugf("log file unavailable: %v", err)
		return nil
	}
	file := clilog.New(dataDir)
	log.AddJSONSink(file)
	return file
}

func recordFailure(file *clilog.File, target *cobra.Command, err error) {
	if file == nil || err == nil {
		return
	}
	classified := clierr.Classify(err)
	file.RecordFailure(clilog.Failure{
		Command: target.CommandPath(),
		Code:    string(classified.Code),
		Message: err.Error(),
	}, os.Environ())
}

func applyCLIConfig(
	program Program,
	target *cobra.Command,
	globalFlags *flags.GlobalFlags,
	collector telemetry.CLICollector,
) telemetry.CLICollector {
	devsyConfig, err := config.LoadConfigWithPathManager(
		program.PathManager(target, globalFlags.DevsyHome),
		globalFlags.Context,
		globalFlags.Provider,
	)
	if err != nil {
		return collector
	}
	return telemetry.ApplyCLIConfig(devsyConfig, collector)
}

func ValidateGlobalFlags(globalFlags *flags.GlobalFlags) error {
	if err := log.ValidateLevel(globalFlags.LogLevel); err != nil {
		return err
	}
	return log.ValidateFormat(globalFlags.LogFormat)
}

func PreRun(cobraCmd *cobra.Command, globalFlags *flags.GlobalFlags, pm config.PathManager) {
	log.Init(log.Config{
		Level:        globalFlags.LogLevel,
		DefaultLevel: DefaultLogLevel(pm, globalFlags),
		Format: ResolveLogFormat(
			globalFlags.LogFormat,
			MachineMode(IsMachineConsumer(
				globalFlags.LogFormat,
				TopLevelCommand(cobraCmd) == InternalCommand,
			)),
		),
		Redactor: secretmask.NewEnvironmentRedactor(os.Environ()),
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
}

func IsMachineLogFormat(format string) bool {
	return format == LogFormatJSON || format == LogFormatLogfmt
}

func LogFormatFromArgs(args []string) string {
	for i, arg := range args {
		name, val, hasValue := strings.Cut(arg, "=")
		if name != FlagLogFormat && name != FlagLogOutput {
			continue
		}
		if hasValue {
			return val
		}
		if i+1 < len(args) {
			return args[i+1]
		}
	}
	return os.Getenv(config.EnvLogFormat)
}

func DefaultLogLevel(pm config.PathManager, globalFlags *flags.GlobalFlags) string {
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

func IsMachineConsumer(logFormat string, isInternal bool) bool {
	switch {
	case isInternal:
		return true
	case os.Getenv(config.EnvUI) == config.BoolTrue:
		return true
	case logFormat != "" && logFormat != LogFormatAuto:
		return IsMachineLogFormat(logFormat)
	default:
		return !term.IsTerminal(int(os.Stderr.Fd()))
	}
}

func ResolveTarget(rootCmd *cobra.Command) *cobra.Command {
	if found, _, err := rootCmd.Find(os.Args[1:]); err == nil && found != nil {
		return found
	}
	return rootCmd
}

func ConfigureOutput(
	rootCmd *cobra.Command,
	globalFlags *flags.GlobalFlags,
	isInternal bool,
	pathManager PathManagerFunc,
) bool {
	logFormat := LogFormatFromArgs(os.Args[1:])
	machineMode := IsMachineConsumer(logFormat, isInternal)
	rootCmd.SilenceErrors = true
	rootCmd.SilenceUsage = machineMode

	log.Init(log.Config{
		Level: globalFlags.LogLevel,
		DefaultLevel: DefaultLogLevel(
			pathManager(ResolveTarget(rootCmd), globalFlags.DevsyHome),
			globalFlags,
		),
		Format:   ResolveLogFormat(logFormat, MachineMode(machineMode)),
		Redactor: secretmask.NewEnvironmentRedactor(os.Environ()),
	})
	return machineMode
}

func TopLevelCommand(cmd *cobra.Command) string {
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

func ExitCodeForError(err error, machineMode MachineMode) int {
	if err == nil {
		return exitcode.Success
	}

	if code, ok := unsafeOutputExitCode(err); ok {
		return code
	}
	cliErr := clierr.Classify(err)

	if cliErr.Code == clierr.CodeUnknown ||
		(!bool(machineMode) && clierr.IsStartFailure(cliErr.Code)) {
		if code, ok := passthroughExitCode(err, machineMode); ok {
			return code
		}
	}

	RenderCLIError(cliErr, machineMode)
	return exitCodeForClassified(err, cliErr.Code)
}

func exitCodeForClassified(err error, code clierr.Code) int {
	if errors.Is(err, clierr.ErrWorkspaceNotFound) {
		return exitcode.Retryable
	}
	switch code {
	case clierr.CodeBuildFailedRecoverable:
		return exitcode.BuildFailedRecoverable
	case clierr.CodeWorkspaceNotRunning:
		return exitcode.WorkspaceNotRunning
	case clierr.CodeConnectionLost:
		return exitcode.ConnectionLost
	default:
		return exitcode.Failure
	}
}

func unsafeOutputExitCode(err error) (int, bool) {
	unsafe, ok := errors.AsType[interface {
		error
		SkipFinalStatus() bool
	}](err)
	if !ok || !unsafe.SkipFinalStatus() {
		return 0, false
	}
	if commandExit, ok := errors.AsType[*clierr.CommandExitError](err); ok {
		return commandExit.Code, true
	}
	return exitcode.Failure, true
}

func commandExitCode(commandExit *clierr.CommandExitError, machineMode MachineMode) int {
	if machineMode || commandExit.Cause != nil {
		RenderCLIError(clierr.Classify(commandExit), machineMode)
	}
	return commandExit.Code
}

func passthroughExitCode(err error, machineMode MachineMode) (int, bool) {
	if commandExit, ok := errors.AsType[*clierr.CommandExitError](err); ok {
		return commandExitCode(commandExit, machineMode), true
	}
	if sshExitErr, ok := errors.AsType[*ssh.ExitError](err); ok {
		if machineMode {
			RenderCLIError(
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
			RenderCLIError(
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

func RenderCLIError(cliErr *clierr.CLIError, machineMode MachineMode) {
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
	redactor := secretmask.NewEnvironmentRedactor(os.Environ())
	fmt.Fprintf(os.Stderr, "Error: %s\n", redactor.Redact(cliErr.Message))
	if cliErr.Code != "" && cliErr.Code != clierr.CodeUnknown {
		fmt.Fprintf(os.Stderr, "Error code: %s\n", redactor.Redact(string(cliErr.Code)))
	}
	writeCLIErrorContext(cliErr.Context, redactor)
	if cliErr.Hint != "" {
		fmt.Fprintf(os.Stderr, "Try: %s\n", redactor.Redact(cliErr.Hint))
	}
}

func writeCLIErrorContext(errContext map[string]string, redactor *secretmask.Redactor) {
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

func ResolveLogFormat(logFormat string, machineMode MachineMode) string {
	switch logFormat {
	case "", LogFormatAuto:
		if machineMode {
			return LogFormatJSON
		}
		return LogFormatText
	case LogFormatPlain:
		return LogFormatText
	default:
		return logFormat
	}
}
