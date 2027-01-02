// Package limitproxy holds the hidden command that serves the network proxy of
// a limited microVM workspace.
package limitproxy

import (
	"encoding/json"
	"errors"
	"io"
	"os/signal"
	"syscall"

	"github.com/devsy-org/devsy/internal/netlimit/vm"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/spf13/cobra"
)

const maxConfigBytes = 1 << 20

func NewCommand() *cobra.Command {
	return &cobra.Command{
		Use:               "limit-proxy",
		Short:             "Run the network proxy of a limited workspace",
		Hidden:            true,
		Args:              cobra.NoArgs,
		SilenceUsage:      true,
		Annotations:       telemetry.NoTelemetryAnnotation(),
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(cmd *cobra.Command, _ []string) error {
			var cfg vm.Config
			input := io.LimitReader(cmd.InOrStdin(), maxConfigBytes)
			if json.NewDecoder(input).Decode(&cfg) != nil {
				return errors.New("read the proxy settings")
			}
			ctx, stop := signal.NotifyContext(cmd.Context(), syscall.SIGTERM)
			defer stop()
			return vm.Serve(ctx, cfg)
		},
	}
}
