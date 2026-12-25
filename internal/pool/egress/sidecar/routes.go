package sidecar

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
)

func loadRoutes(path string) ([]egress.Route, error) {
	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read egress routes: %w", err)
	}
	var routes []egress.Route
	if json.Unmarshal(data, &routes) != nil {
		return nil, errors.New("parse egress routes")
	}
	return routes, nil
}

func startRoutes(
	ctx context.Context, cfg Config, bind string, sender *channel.Sender,
) (func() error, error) {
	if cfg.RoutesFile == "" {
		return func() error { return nil }, nil
	}
	routes, err := loadRoutes(cfg.RoutesFile)
	if err != nil {
		return nil, err
	}
	deny, err := cfg.denyPrefixes()
	if err != nil {
		return nil, err
	}
	handler, err := egress.NewRouteHandler(egress.RouteConfig{
		Routes: routes, Deny: deny, Recorder: sender, Healthy: sender.Healthy,
	})
	if err != nil {
		return nil, err
	}
	addr, err := netip.ParseAddrPort(bind)
	if err != nil {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "tcp",
		net.JoinHostPort(addr.Addr().String(), strconv.Itoa(cfg.BindPort+1)))
	if err != nil {
		return nil, fmt.Errorf("egress route listen: %w", err)
	}
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- egress.ServeRoutes(ctx, listener, handler) }()
	return func() error {
		cancel()
		return <-done
	}, nil
}
