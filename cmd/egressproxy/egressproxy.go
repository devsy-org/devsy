package egressproxy

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"syscall"

	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/spf13/cobra"
)

func NewCommand() *cobra.Command {
	var configPath, bindAddress string
	cmd := &cobra.Command{
		Use:               "egress-proxy",
		Short:             "Run the egress proxy of a pool session",
		Hidden:            true,
		Args:              cobra.NoArgs,
		SilenceUsage:      true,
		Annotations:       telemetry.NoTelemetryAnnotation(),
		PersistentPreRunE: func(*cobra.Command, []string) error { return nil },
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return RunFile(cobraCmd.Context(), configPath, bindAddress)
		},
	}
	cmd.Flags().StringVar(&configPath, "config", "", "path of the egress.json file")
	_ = cmd.MarkFlagRequired("config")
	cmd.Flags().StringVar(&bindAddress, "bind-address", "", "listen on this address only")
	return cmd
}

func RunFile(ctx context.Context, configPath string, bindAddress ...string) error {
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
	if cfg, err = bindTo(cfg, bindAddress); err != nil {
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

func bindTo(cfg sidecar.Config, address []string) (sidecar.Config, error) {
	if len(address) == 0 || address[0] == "" {
		return cfg, nil
	}
	ip, err := netip.ParseAddr(address[0])
	if err != nil || !ip.Is4() {
		return cfg, errors.New("--bind-address must be an IPv4 address")
	}
	cfg.BindNetwork = netip.PrefixFrom(ip, ip.BitLen()).String()
	return cfg, nil
}
