package context

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/cmd/flags"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/spf13/cobra"
)

// SetOptionsCmd holds the setOptions cmd flags.
type SetOptionsCmd struct {
	*flags.GlobalFlags

	Options []string
}

// NewSetOptionsCmd creates a new command.
func NewSetOptionsCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &SetOptionsCmd{
		GlobalFlags: flags,
	}
	setOptionsCmd := &cobra.Command{
		Use:   "set",
		Short: "Set a context's options",
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			if len(args) > 1 {
				return fmt.Errorf("specify the context")
			}

			devsyContext := ""
			if len(args) == 1 {
				devsyContext = args[0]
			}

			return cmd.Run(cobraCmd.Context(), devsyContext)
		},
	}

	cliflags.Add(
		setOptionsCmd,
		cliflags.StringArray(&cmd.Options, names.Option, []string{}, "context option in the form KEY=VALUE").
			Shorthand("o"),
	)
	return setOptionsCmd
}

// Run runs the command logic.
func (cmd *SetOptionsCmd) Run(ctx context.Context, context string) error {
	return config.UpdateConfig("", "", func(devsyConfig *config.Config) error {
		if context == "" {
			context = cmd.Context
		}
		if context == "" {
			context = devsyConfig.DefaultContext
		}
		if devsyConfig.Contexts[context] == nil {
			return fmt.Errorf("context %q doesn't exist", context)
		}

		if len(cmd.Options) > 0 {
			if err := setOptions(devsyConfig, context, cmd.Options); err != nil {
				return err
			}
		}

		return nil
	})
}
