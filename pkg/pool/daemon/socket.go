package daemon

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"

	"github.com/devsy-org/devsy/pkg/pool/egress/channel"
	"github.com/devsy-org/devsy/pkg/pool/engine"
	"github.com/devsy-org/devsy/pkg/pool/session"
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

func dispatch(ctx context.Context, conn net.Conn, eng *engine.Engine, handle Handler) {
	if handle == nil || ctx.Err() != nil {
		_ = conn.Close()
		return
	}
	handle(ctx, conn, eng)
}

func accept(ctx context.Context, ln net.Listener, eng *engine.Engine, handle Handler) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = ln.Close() })
	defer stop()
	defer func() { _ = ln.Close() }()
	for ctx.Err() == nil {
		conn, err := ln.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("accept pool connection: %w", err)
		}
		go dispatch(ctx, conn, eng, handle)
	}
	return nil
}
