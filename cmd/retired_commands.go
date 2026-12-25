package cmd

import (
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/spf13/cobra"
)

type retiredCommand struct {
	parent      []string
	name        string
	replacement string
}

var retiredCommands = []retiredCommand{
	{name: "batch", replacement: "devsy repos"},
	{name: "compare", replacement: "devsy agent compare"},
	{name: "land", replacement: "devsy branch merge"},
	{name: "repro", replacement: "devsy reproduce"},
	{parent: []string{"workspace"}, name: "task", replacement: "devsy workspace operation"},
}

func addRetiredCommands(root *cobra.Command) {
	for _, retired := range retiredCommands {
		parent := root
		if len(retired.parent) > 0 {
			found, _, err := root.Find(retired.parent)
			if err != nil {
				continue
			}
			parent = found
		}
		parent.AddCommand(newRetiredCmd(retired))
	}
}

func newRetiredCmd(retired retiredCommand) *cobra.Command {
	old := strings.Join(append(append([]string{"devsy"}, retired.parent...), retired.name), " ")
	return &cobra.Command{
		Use:                retired.name,
		Hidden:             true,
		DisableFlagParsing: true,
		RunE: func(*cobra.Command, []string) error {
			return &clierr.CLIError{
				Code:    clierr.CodeUnknown,
				Message: fmt.Sprintf("%q is now %q", old, retired.replacement),
				Hint:    fmt.Sprintf("Run '%s --help' to see its commands.", retired.replacement),
			}
		},
	}
}
