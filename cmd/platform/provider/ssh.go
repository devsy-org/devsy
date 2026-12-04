package provider

import (
	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
)

// NewSshCmd creates a new command.
func NewSshCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return newDialActionCmd(globalFlags, "ssh", "Runs ssh on a workspace", config.EnvFlagsSSH)
}
