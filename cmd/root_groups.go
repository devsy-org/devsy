package cmd

import (
	"fmt"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/clihelp"
	"github.com/spf13/cobra"
)

const suggestionDistance = 2

func rejectUnknownSubcommands(parent *cobra.Command) {
	for _, child := range parent.Commands() {
		rejectUnknownSubcommands(child)
		if child.Runnable() || !child.HasSubCommands() {
			continue
		}
		if child.Annotations == nil {
			child.Annotations = map[string]string{}
		}
		child.Annotations[clihelp.GroupAnnotation] = "true"
		child.Args = unknownSubcommand
		child.RunE = func(group *cobra.Command, _ []string) error {
			return group.Help()
		}
	}
}

func unknownSubcommand(group *cobra.Command, args []string) error {
	if len(args) == 0 {
		return nil
	}
	hint := fmt.Sprintf("Run '%s --help' to see its commands.", group.CommandPath())
	if group.Name() == workspaceCommandName && args[0] == "rebuild" {
		hint = fmt.Sprintf("Run '%s up <workspace> --recreate' instead.", group.CommandPath())
	} else if nearest := nearestSubcommand(group, args[0]); nearest != "" {
		hint = fmt.Sprintf("Did you mean '%s %s'?", group.CommandPath(), nearest)
	}
	return &clierr.CLIError{
		Code:    clierr.CodeUnknown,
		Message: fmt.Sprintf("unknown command %q for %q", args[0], group.CommandPath()),
		Hint:    hint,
	}
}

func nearestSubcommand(group *cobra.Command, typed string) string {
	for distance := 1; distance <= suggestionDistance; distance++ {
		group.SuggestionsMinimumDistance = distance
		if suggestions := group.SuggestionsFor(typed); len(suggestions) > 0 {
			return suggestions[0]
		}
	}
	return ""
}
