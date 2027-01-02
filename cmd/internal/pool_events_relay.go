package cmdinternal

import (
	"github.com/devsy-org/devsy/internal/pool/egress/relay"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/spf13/cobra"
)

func NewPoolEventsRelayCmd() *cobra.Command {
	var socket string
	cmd := &cobra.Command{
		Use:               relay.CommandName,
		Short:             "Relay pool proxy events to the controller",
		Hidden:            true,
		Args:              cobra.NoArgs,
		SilenceUsage:      true,
		Annotations:       telemetry.NoTelemetryAnnotation(),
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(cmd *cobra.Command, _ []string) error {
			return relay.Serve(cmd.Context(), socket, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringVar(&socket, "socket", "", "path of the events socket to listen on")
	_ = cmd.MarkFlagRequired("socket")
	return cmd
}
