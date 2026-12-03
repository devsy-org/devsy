package cmd

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/cmd/dependency"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/clierr"
	"github.com/devsy-org/devsy/pkg/exitcode"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/devsy-org/devsy/pkg/output"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

const dependencyHelpTopic = "help"

type dependencyRoute struct {
	active     bool
	completion bool
	inspect    bool
}

func runPassiveCLI(args []string) (int, bool) {
	if !slices.Contains(args, dependency.CommandName) {
		return 0, false
	}
	root, _ := buildRoot(false)
	root.InitDefaultHelpFlag()
	root.InitDefaultHelpCmd()
	route := resolveDependencyRoute(root, args)
	if !route.active {
		return 0, false
	}
	if route.completion {
		_, _ = fmt.Fprintf(root.OutOrStdout(), ":%d\n", cobra.ShellCompDirectiveNoFileComp)
		return exitcode.Success, true
	}
	fs := dependencyFlags(root, route.inspect)
	machineMode := dependencyJSON(fs, args)
	root.SetArgs(args)
	return executeDependencyCLI(root, machineMode), true
}

func resolveDependencyRoute(root *cobra.Command, args []string) dependencyRoute {
	route := findDependencyRoute(root.Flags(), args)
	if route.completion {
		return route
	}
	target, raw, _ := root.Find(args)
	if topLevelCommand(target) == dependency.CommandName {
		route.active = true
		route.inspect = route.inspect || target.Name() == dependency.InspectName
		return route
	}
	if !route.active && target.Name() == dependencyHelpTopic {
		topic, _, _ := root.Find(raw)
		route.active = topLevelCommand(topic) == dependency.CommandName
	}
	return route
}

func findDependencyRoute(fs *pflag.FlagSet, args []string) dependencyRoute {
	word, rest := findCLIOperand(fs, args, false)
	if word != cobra.ShellCompRequestCmd && word != cobra.ShellCompNoDescRequestCmd {
		return dependencyTopic(fs, word, rest)
	}
	if len(rest) == 0 {
		return dependencyRoute{}
	}
	incomplete := rest[len(rest)-1]
	word, rest = findCLIOperand(fs, rest[:len(rest)-1], false)
	route := dependencyTopic(fs, word, rest)
	if !route.active && incomplete == dependency.CommandName &&
		(word == "" || word == dependencyHelpTopic) {
		topic, _ := findCLIOperand(fs, rest, true)
		route.active = topic == ""
	}
	route.completion = route.active
	return route
}

func dependencyTopic(fs *pflag.FlagSet, word string, rest []string) dependencyRoute {
	switch word {
	case dependency.CommandName:
		child, _ := findCLIOperand(fs, rest, false)
		return dependencyRoute{active: true, inspect: child == dependency.InspectName}
	case dependencyHelpTopic:
		topic, _ := findCLIOperand(fs, rest, true)
		return dependencyRoute{active: topic == dependency.CommandName}
	default:
		return dependencyRoute{}
	}
}

func dependencyFlags(root *cobra.Command, inspect bool) *pflag.FlagSet {
	if !inspect {
		return root.Flags()
	}
	target, _, _ := root.Find([]string{dependency.CommandName, dependency.InspectName})
	target.InitDefaultHelpFlag()
	return target.Flags()
}

func findCLIOperand(fs *pflag.FlagSet, args []string, afterTerminator bool) (string, []string) {
	for len(args) > 0 {
		word := args[0]
		args = args[1:]
		switch {
		case word == "--":
			if afterTerminator && len(args) > 0 {
				return args[0], args[1:]
			}
			return "", nil
		case word == "-" || !strings.HasPrefix(word, "-"):
			return word, args
		default:
			_, args = consumeCLIFlag(fs, word, args)
		}
	}
	return "", nil
}

type cliFlagValue struct {
	name  string
	value string
}

func consumeCLIFlag(fs *pflag.FlagSet, word string, rest []string) (cliFlagValue, []string) {
	if long, ok := strings.CutPrefix(word, "--"); ok {
		name, value, assigned := strings.Cut(long, "=")
		if flag := fs.Lookup(name); flag != nil {
			return consumeCLIFlagValue(flag, value, assigned, rest)
		}
		return cliFlagValue{}, rest
	}
	return consumeCLIShorthand(fs, word[1:], rest)
}

func consumeCLIShorthand(fs *pflag.FlagSet, word string, rest []string) (cliFlagValue, []string) {
	for i := range len(word) {
		flag := fs.ShorthandLookup(word[i : i+1])
		if flag == nil {
			break
		}
		suffix := word[i+1:]
		if value, ok := strings.CutPrefix(suffix, "="); ok {
			return consumeCLIFlagValue(flag, value, true, rest)
		}
		if flag.NoOptDefVal == "" {
			return consumeCLIFlagValue(flag, suffix, suffix != "", rest)
		}
	}
	return cliFlagValue{}, rest
}

func consumeCLIFlagValue(
	flag *pflag.Flag, value string, assigned bool, rest []string,
) (cliFlagValue, []string) {
	switch {
	case assigned:
		return cliFlagValue{name: flag.Name, value: value}, rest
	case flag.NoOptDefVal != "":
		return cliFlagValue{name: flag.Name, value: flag.NoOptDefVal}, rest
	case len(rest) > 0:
		return cliFlagValue{name: flag.Name, value: rest[0]}, rest[1:]
	default:
		return cliFlagValue{}, rest
	}
}

func dependencyJSON(fs *pflag.FlagSet, args []string) bool {
	options := dependencyModes{format: "auto"}
	for len(args) > 0 {
		word := args[0]
		args = args[1:]
		if word == "--" {
			break
		}
		if word == "-" || !strings.HasPrefix(word, "-") {
			continue
		}
		var flag cliFlagValue
		flag, args = consumeCLIFlag(fs, word, args)
		options.apply(flag)
	}
	mode, err := dependency.ResultMode(options.explicitJSON, options.format)
	if err != nil {
		mode, _ = dependency.ResultMode(false, "auto")
	}
	return mode == output.ModeJSON
}

type dependencyModes struct {
	explicitJSON bool
	format       string
}

func (m *dependencyModes) apply(flag cliFlagValue) {
	switch flag.name {
	case dependency.JSONFlag:
		if value, err := strconv.ParseBool(flag.value); err == nil {
			m.explicitJSON = value
		}
	case names.ResultFormat:
		m.format = flag.value
	}
}

func executeDependencyCLI(root *cobra.Command, machineMode bool) (code int) {
	defer func() {
		if recover() != nil {
			renderCLIError(&clierr.CLIError{
				Code: clierr.CodePanic, Message: "dependency inspection failed internally",
			}, machineMode)
			code = exitcode.Failure
		}
	}()
	if err := flags.BindPassiveGlobalEnv(root.PersistentFlags()); err != nil {
		renderCLIError(&clierr.CLIError{
			Code: clierr.CodeUnknown, Message: "invalid inherited flag for dependency inspection",
		}, machineMode)
		return exitcode.Failure
	}
	if err := root.Execute(); err != nil {
		safe, ok := errors.AsType[*clierr.CLIError](err)
		if !ok {
			safe = &clierr.CLIError{
				Code: clierr.CodeUnknown, Message: "invalid dependency inspection invocation",
			}
		}
		renderCLIError(safe, machineMode)
		return exitcode.Failure
	}
	return exitcode.Success
}
