package flags

import (
	"errors"
	"time"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/cobra"
)

type SetupGate struct {
	Run     string
	Timeout time.Duration
}

func (g *SetupGate) Register(cmd *cobra.Command) {
	Add(
		cmd,
		String(
			&g.Run,
			names.RequireSetup,
			"",
			"Require this workspace up run to have passed, including deferred hooks",
		),
		Duration(
			&g.Timeout,
			names.SetupTimeout,
			0,
			"Wait this long for the required setup run (0 checks once)",
		),
	)
}

func (g *SetupGate) Validate(cmd *cobra.Command, _ []string) error {
	if !cmd.Flags().Changed(names.RequireSetup) && !cmd.Flags().Changed(names.SetupTimeout) {
		return nil
	}
	if g.Run == "" || g.Run == "latest" || g.Timeout < 0 {
		return errors.New(
			"supply an exact --require-setup run ID and a nonnegative --setup-timeout",
		)
	}
	return nil
}
