package inworkspace

import (
	"github.com/devsy-org/devsy/internal/terminal"
	"github.com/spf13/cobra"
)

func NewTerminalCmd() *cobra.Command {
	var host bool
	command := &cobra.Command{
		Use:    terminal.Command + " <session>",
		Short:  "Attaches to a named terminal session",
		Args:   cobra.ExactArgs(1),
		Hidden: true,
		RunE: func(_ *cobra.Command, args []string) error {
			if host {
				return terminal.Host(args[0])
			}
			return terminal.Attach(
				args[0],
				[]string{"internal", terminal.Command, "--host", args[0]},
			)
		},
	}
	command.Flags().BoolVar(&host, "host", false, "Keep the session's shell")
	return command
}
