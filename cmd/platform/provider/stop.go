package provider

import (
	storagev1 "github.com/devsy-org/api/pkg/apis/storage/v1"
	"github.com/devsy-org/devsy/cmd/platform/flags"
	"github.com/spf13/cobra"
)

// NewStopCmd creates a new command.
func NewStopCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	return newDialActionCmd(
		globalFlags,
		"stop",
		"Runs stop on a workspace",
		storagev1.DevsyFlagsStop,
	)
}
