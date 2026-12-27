package cmd

import (
	"fmt"
	"regexp"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/spf13/cobra"
)

const workspaceCommandName = "workspace"

var unknownRootCommandPattern = regexp.MustCompile(`^unknown command "([^"]+)" for "devsy"`)

func hintWorkspaceCommand(root *cobra.Command, err error) error {
	if err == nil {
		return nil
	}
	match := unknownRootCommandPattern.FindStringSubmatch(err.Error())
	if match == nil {
		return err
	}
	found, _, findErr := root.Find([]string{workspaceCommandName, match[1]})
	if findErr != nil || found.Parent() == nil || found.Parent().Name() != workspaceCommandName {
		return err
	}
	return &clierr.CLIError{
		Code:    clierr.CodeUnknown,
		Message: match[0],
		Hint:    fmt.Sprintf("Run '%s' instead.", found.CommandPath()),
	}
}
