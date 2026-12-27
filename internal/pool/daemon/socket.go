package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/session"
)

// Handler owns an accepted connection. Its context ends when acceptance stops.
type Handler func(context.Context, net.Conn, *engine.Engine)

func listen(lock *session.Lock, path string) (net.Listener, error) {
	if err := lock.Verify(); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		return nil, fmt.Errorf("stat pool socket: %w", err)
	case info.Mode().Type() != os.ModeSocket:
		return nil, errors.New("pool socket path exists and is not a Unix socket")
	default:
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove stale pool socket: %w", err)
		}
	}
	return channel.Listen(path)
}

const (
	maxConnections = 64
	maxRunStreams  = 1 << 29
)

type connectionSlots chan struct{}

func (slots connectionSlots) dispatch(
	ctx context.Context,
	conn net.Conn,
	eng *engine.Engine,
	handle Handler,
) {
	select {
	case slots <- struct{}{}:
		go func() {
			defer func() { <-slots }()
			defer func() { _ = conn.Close() }()
			if ctx.Err() == nil && handle != nil {
				handle(ctx, conn, eng)
			}
		}()
	default:
		_ = conn.Close()
	}
}

func accept(ctx context.Context, ln net.Listener, eng *engine.Engine, handle Handler) error {
	return make(connectionSlots, maxConnections).accept(ctx, ln, eng, handle)
}

func slotsFor(capacity poolconfig.Capacity) connectionSlots {
	streams := min(max(capacity.MaxConcurrent, 0), maxRunStreams) +
		min(max(capacity.MaxQueued, 0), maxRunStreams)
	return make(connectionSlots, maxConnections+streams)
}

func (slots connectionSlots) accept(
	ctx context.Context, ln net.Listener, eng *engine.Engine, handle Handler,
) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	defer func() { _ = ln.Close() }()
	var delay time.Duration
	for ctx.Err() == nil {
		conn, err := ln.Accept()
		if err == nil {
			delay = 0
			slots.dispatch(ctx, conn, eng, handle)
			continue
		}
		if ctx.Err() != nil {
			return nil
		}
		if !retryAccept(err) {
			return fmt.Errorf("accept pool connection: %w", err)
		}
		delay = min(max(2*delay, 5*time.Millisecond), 100*time.Millisecond)
		waitAccept(ctx, delay)
	}
	return nil
}

func retryAccept(err error) bool {
	if errors.Is(err, syscall.EMFILE) || errors.Is(err, syscall.ENFILE) ||
		errors.Is(err, syscall.ECONNABORTED) {
		return true
	}
	var network interface {
		error
		Timeout() bool
		Temporary() bool
	}
	return errors.As(err, &network) && (network.Timeout() || network.Temporary())
}

func waitAccept(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}
