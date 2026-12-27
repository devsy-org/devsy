//go:build linux || darwin

package daemon

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/stretchr/testify/require"
)

func TestAcceptPeerCredentials(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root is the current user")
	}
	for _, tc := range []struct {
		name string
		uid  int64
		err  error
		read bool
	}{
		{name: "root"},
		{name: "error", uid: int64(os.Geteuid()), err: errors.New("peer error")},
		{name: "current user", uid: int64(os.Geteuid()), read: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := new(trackedSocket)
			api := socketAPI{peerUID: func(net.Conn) (int64, error) { return tc.uid, tc.err }}
			api.handle(t.Context(), conn, nil)
			require.True(t, conn.closed)
			require.Equal(t, tc.read, conn.read)
		})
	}
}

func TestConnectionSlotReleased(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slots := make(connectionSlots, maxConnections)
		entered := make(chan struct{}, maxConnections+1)
		release := make(chan struct{})
		handle := func(context.Context, net.Conn, *engine.Engine) {
			entered <- struct{}{}
			<-release
		}
		defer close(release)
		for range maxConnections {
			conn, peer := net.Pipe()
			defer func() { _ = peer.Close() }()
			slots.dispatch(t.Context(), conn, nil, handle)
			<-entered
		}
		conn, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		slots.dispatch(t.Context(), conn, nil, handle)
		var b [1]byte
		_, err := peer.Read(b[:])
		require.ErrorIs(t, err, io.EOF)
		require.Empty(t, entered)
		release <- struct{}{}
		synctest.Wait()
		conn, next := net.Pipe()
		defer func() { _ = next.Close() }()
		slots.dispatch(t.Context(), conn, nil, handle)
		<-entered
	})
}

func TestAcceptRetryErrors(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		steps := make(chan acceptStep, 4)
		for _, err := range []error{syscall.EMFILE, syscall.ENFILE, syscall.ECONNABORTED} {
			steps <- acceptStep{err: fmt.Errorf("wrapped: %w", err)}
		}
		conn, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		steps <- acceptStep{conn: conn}
		ticks := make(chan time.Time, 5)
		served := make(chan struct{}, 1)
		result := make(chan error, 1)
		go func() {
			result <- accept(ctx, scriptedListener{steps: steps, ticks: ticks}, nil,
				func(context.Context, net.Conn, *engine.Engine) { served <- struct{}{} })
		}()
		<-served
		fatal := errors.New("boom")
		steps <- acceptStep{err: fatal}
		require.ErrorIs(t, <-result, fatal)
	})
}

func TestAcceptBackoffCapAndReset(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		steps := make(chan acceptStep, 10)
		for range 7 {
			steps <- acceptStep{err: syscall.EMFILE}
		}
		conn, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		steps <- acceptStep{conn: conn}
		steps <- acceptStep{err: syscall.EMFILE}
		steps <- acceptStep{err: errors.New("stop")}
		ticks := make(chan time.Time, 10)
		err := accept(t.Context(), scriptedListener{steps: steps, ticks: ticks}, nil, nil)
		require.Error(t, err)
		last := <-ticks
		for _, delay := range []time.Duration{5, 10, 20, 40, 80, 100, 100, 0, 5} {
			next := <-ticks
			require.Equal(t, delay*time.Millisecond, next.Sub(last))
			last = next
		}
	})
}

func TestAcceptHandlerContext(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		steps := make(chan acceptStep, 1)
		conn, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		steps <- acceptStep{conn: conn}
		ticks := make(chan time.Time, 2)
		started := make(chan context.Context, 1)
		result := make(chan error, 1)
		go func() {
			result <- accept(ctx, scriptedListener{steps: steps, ticks: ticks}, nil,
				func(ctx context.Context, _ net.Conn, _ *engine.Engine) {
					started <- ctx
					<-ctx.Done()
				})
		}()
		handlerCtx := <-started
		cancel()
		<-handlerCtx.Done()
		close(steps)
		require.NoError(t, <-result)

		conn, other := net.Pipe()
		defer func() { _ = other.Close() }()
		called := make(chan struct{}, 1)
		make(connectionSlots, maxConnections).dispatch(ctx, conn, nil,
			func(context.Context, net.Conn, *engine.Engine) { called <- struct{}{} })
		synctest.Wait()
		var b [1]byte
		_, err := other.Read(b[:])
		require.ErrorIs(t, err, io.EOF)
		require.Empty(t, called)
	})
}

func TestAcceptRefusesConnectionPastCap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const connLimit = 64
		ctx, cancel := context.WithCancel(t.Context())
		steps := make(chan acceptStep, connLimit+1)
		peers := make([]net.Conn, 0, connLimit+1)
		for range connLimit + 1 {
			conn, peer := net.Pipe()
			defer func() { _ = peer.Close() }()
			peers = append(peers, peer)
			steps <- acceptStep{conn: conn}
		}
		entered := make(chan struct{}, connLimit+1)
		release := make(chan struct{})
		var once sync.Once
		stop := func() {
			once.Do(func() {
				cancel()
				close(steps)
				close(release)
			})
		}
		defer stop()
		result := make(chan error, 1)
		go func() {
			result <- accept(ctx, scriptedListener{steps: steps, ticks: make(chan time.Time, connLimit+2)}, nil,
				func(context.Context, net.Conn, *engine.Engine) {
					entered <- struct{}{}
					<-release
				})
		}()
		synctest.Wait()
		require.Len(t, entered, connLimit)
		var b [1]byte
		_, err := peers[connLimit].Read(b[:])
		require.ErrorIs(t, err, io.EOF)
		stop()
		require.NoError(t, <-result)
	})
}
