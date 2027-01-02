// Package vm runs the computer side of a microVM workspace limit: a proxy
// behind a Unix socket that only the limited sandbox reaches over vsock.
package vm

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
)

const (
	Port = 3128

	sessionID   = "sandbox"
	unusedBind  = "127.0.0.1:0"
	markerCheck = 500 * time.Millisecond
	logFile     = "proxy.log"
)

// Config is what the proxy process reads on stdin. It holds key values, so it
// is never written to disk.
type Config struct {
	Socket     string                 `json:"socket"`
	Log        string                 `json:"log"`
	Marker     string                 `json:"marker"`
	Generation string                 `json:"generation"`
	Allow      []poolconfig.AllowRule `json:"allow"`
	Routes     []egress.Route         `json:"routes"`
}

type recorder struct{ log *slog.Logger }

func (r recorder) Denied(d egress.Denial) {
	r.log.Info(sidecar.RefusedMessage,
		"host", d.Host, "port", d.Port, "reason", string(d.Reason))
}

func (recorder) Allowed(egress.Allow) bool { return true }

// Serve runs the proxy until ctx ends or the marker stops naming this process.
func Serve(ctx context.Context, cfg Config) error {
	log, err := os.OpenFile(filepath.Clean(cfg.Log), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	defer func() { _ = log.Close() }()
	proxy, err := assemble(cfg, recorder{log: slog.New(slog.NewJSONHandler(log, nil))})
	if err != nil {
		return err
	}
	listener, err := listen(ctx, cfg.Socket)
	if err != nil {
		return err
	}
	if err := proxy.ListenOn(listener); err != nil {
		return errors.Join(err, listener.Close())
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go watchMarker(ctx, cancel, cfg)
	return proxy.Serve(ctx)
}

func assemble(cfg Config, record egress.Recorder) (*egress.Proxy, error) {
	policy, err := egress.New(
		poolconfig.Egress{Default: poolconfig.EgressDeny, Allow: cfg.Allow}, nil)
	if err != nil {
		return nil, err
	}
	routes, err := egress.NewRouteHandler(egress.RouteConfig{
		Routes: cfg.Routes, Recorder: record,
	})
	if err != nil {
		return nil, err
	}
	return egress.NewProxy(egress.Config{
		Bind: unusedBind, SessionID: sessionID,
		Dialer: egress.NewDialer(policy), Recorder: record, Plain: routes,
	})
}

func listen(ctx context.Context, socket string) (net.Listener, error) {
	if err := os.MkdirAll(filepath.Dir(socket), 0o700); err != nil {
		return nil, err
	}
	if err := os.Remove(socket); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := (&net.ListenConfig{}).Listen(ctx, "unix", socket)
	if err != nil {
		return nil, fmt.Errorf("listen for the sandbox: %w", err)
	}
	if unix, ok := listener.(*net.UnixListener); ok {
		unix.SetUnlinkOnClose(false)
	}
	return listener, os.Chmod(socket, 0o600)
}

func watchMarker(ctx context.Context, cancel context.CancelFunc, cfg Config) {
	ticker := time.NewTicker(markerCheck)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			current, err := os.ReadFile(filepath.Clean(cfg.Marker))
			if err != nil || string(current) != cfg.Generation {
				cancel()
				return
			}
		}
	}
}
