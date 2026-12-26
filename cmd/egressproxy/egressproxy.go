package egressproxy

import (
	"context"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"syscall"

	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	var configPath string
	cmd := &cobra.Command{
		Use:               "egress-proxy",
		Short:             "Run the egress proxy of a pool session",
		Hidden:            true,
		Args:              cobra.NoArgs,
		SilenceUsage:      true,
		Annotations:       telemetry.NoTelemetryAnnotation(),
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return RunFile(cobraCmd.Context(), configPath)
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "path of the egress.json file")
	_ = cmd.MarkFlagRequired("config")
	return cmd
}

func RunFile(ctx context.Context, configPath string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		stop()
	}()
	cfg, err := sidecar.Load(configPath)
	if err != nil {
		return err
	}
	logger := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	return sidecar.Run(ctx, cfg, sidecar.Options{
		Logger: logger,
		Listening: func(addr net.Addr) {
			logger.Info("egress proxy listening", "address", addr.String())
		},
	})
}
