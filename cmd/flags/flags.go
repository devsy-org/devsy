package flags

import (
	"errors"
	"os"

	pkgflags "github.com/devsy-org/devsy/pkg/flags"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/devsy-org/devsy/pkg/platform"
	flag "github.com/spf13/pflag"
)

type GlobalFlags struct {
	Context   string
	Provider  string
	AgentDir  string
	DevsyHome string
	UID       string
	Owner     platform.OwnerFilter

	LogOutput    string
	LogLevel     string
	ResultFormat string
	Verbosity    int
	Quiet        bool
	Debug        bool
	NoStatus     bool
}

// SetGlobalFlags applies the global flags.
func SetGlobalFlags(flags *flag.FlagSet) *GlobalFlags {
	globalFlags := DefineGlobalFlags(flags)
	BindGlobalEnv(flags)
	return globalFlags
}

func DefineGlobalFlags(flags *flag.FlagSet) *GlobalFlags {
	globalFlags := &GlobalFlags{}

	registerCoreFlags(flags, globalFlags)
	registerOutputFlags(flags, globalFlags)
	registerVerbosityFlags(flags, globalFlags)
	registerHiddenFlags(flags, globalFlags)
	return globalFlags
}

func registerCoreFlags(flags *flag.FlagSet, globalFlags *GlobalFlags) {
	flags.StringVar(
		&globalFlags.DevsyHome,
		names.Home,
		"",
		"If defined will override the default devsy home",
	)
	flags.StringVar(
		&globalFlags.LogLevel,
		names.LogLevel,
		"",
		"The log level override. Can be error, warn, info, debug, or trace",
	)
	flags.StringVar(&globalFlags.Context, names.Context, "", "The context to use")
	flags.StringVar(
		&globalFlags.Provider,
		names.Provider,
		"",
		"The provider to use. Needs to be configured for the selected context",
	)
}

func registerOutputFlags(flags *flag.FlagSet, globalFlags *GlobalFlags) {
	flags.BoolVar(
		&globalFlags.NoStatus, names.NoStatus, false,
		"Suppress live CLI progress messages; preserve results, errors, and recorded events",
	)
	flags.StringVar(
		&globalFlags.ResultFormat,
		names.ResultFormat,
		"auto",
		"The result output format. Can be json, plain, or auto (auto picks plain on a TTY and json when piped)",
	)
	flags.StringVar(
		&globalFlags.LogOutput,
		names.LogOutput,
		"text",
		"The log format to use. Can be text, json, or logfmt",
	)
	flags.StringVar(&globalFlags.LogOutput, names.LogFormat, "text", "Alias for --log-output")
	_ = flags.MarkHidden(names.LogFormat)
}

func registerVerbosityFlags(flags *flag.FlagSet, globalFlags *GlobalFlags) {
	flags.CountVarP(
		&globalFlags.Verbosity,
		names.Verbose,
		"v",
		"Increase log verbosity (-v=info, -vv=debug, -vvv=trace)",
	)
	flags.BoolVarP(
		&globalFlags.Quiet,
		names.Quiet,
		"q",
		false,
		"Suppress all log output except errors",
	)
	flags.BoolVar(
		&globalFlags.Debug,
		names.Debug,
		false,
		"Enable debug logging (equivalent to -vv)",
	)
}

func registerHiddenFlags(flags *flag.FlagSet, globalFlags *GlobalFlags) {
	flags.Var(&globalFlags.Owner, names.Owner, "Show platform workspaces for owner")
	_ = flags.MarkHidden(names.Owner)
	flags.StringVar(&globalFlags.UID, names.UID, "", "Set UID for workspace")
	_ = flags.MarkHidden(names.UID)
	flags.StringVar(
		&globalFlags.AgentDir,
		names.AgentDir,
		"",
		"The data folder where agent data is stored.",
	)
	_ = flags.MarkHidden(names.AgentDir)
}

var globalEnvFlags = [...]string{names.Home, names.Context, names.Provider, names.Debug}

func BindGlobalEnv(flags *flag.FlagSet) {
	for _, name := range globalEnvFlags {
		pkgflags.BindEnv(flags, name)
	}
}

func BindPassiveGlobalEnv(flags *flag.FlagSet) error {
	for _, name := range globalEnvFlags {
		if err := bindPassiveEnvFlag(flags, name); err != nil {
			return err
		}
	}
	return nil
}

func bindPassiveEnvFlag(flags *flag.FlagSet, name string) error {
	envName := pkgflags.EnvName(name)
	if err := flags.SetAnnotation(name, pkgflags.EnvAnnotation, []string{envName}); err != nil {
		return err
	}
	value := os.Getenv(envName)
	if value != "" && flags.Set(name, value) != nil {
		return errors.New("invalid inherited flag for dependency inspection")
	}
	return nil
}
