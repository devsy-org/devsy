package flags

import (
	pkgflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/platform"
	flag "github.com/spf13/pflag"
)

type GlobalFlags struct {
	Context   string
	Provider  string
	AgentDir  string
	DevsyHome string
	UID       string
	Owner     platform.OwnerFilter

	LogLevel     string
	LogFormat    string
	ResultFormat string
	NoStatus     bool

	NoHostCredentials bool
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
		"The log level written to stderr. Can be error, warn, info, debug, or trace (default warn)",
	)
	flags.StringVar(&globalFlags.Context, names.Context, "", "The context to use")
	flags.StringVar(
		&globalFlags.Provider,
		names.Provider,
		"",
		"The provider to use. Needs to be configured for the selected context",
	)
	flags.BoolVar(
		&globalFlags.NoHostCredentials, names.NoHostCredentials, false,
		"Do not forward or copy this computer's credentials into workspaces during this command",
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
		"The result format written to stdout. Can be auto, text, plain, or json "+
			"(auto picks text on a TTY and json when piped)",
	)
	flags.StringVar(
		&globalFlags.LogFormat,
		names.LogFormat,
		"auto",
		"The log format written to stderr. Can be auto, text, plain, json, or logfmt "+
			"(auto picks text on a TTY and json when piped)",
	)
}

func registerHiddenFlags(flags *flag.FlagSet, globalFlags *GlobalFlags) {
	flags.StringVar(&globalFlags.LogFormat, names.LogOutput, "auto", "Alias for --log-format")
	_ = flags.MarkHidden(names.LogOutput)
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

var globalEnvFlags = [...]string{
	names.Home,
	names.Context,
	names.Provider,
	names.LogLevel,
	names.LogFormat,
	names.ResultFormat,
	names.NoStatus,
	names.NoHostCredentials,
}

func BindGlobalEnv(flags *flag.FlagSet) {
	for _, name := range globalEnvFlags {
		pkgflags.BindEnv(flags, name)
	}
}
