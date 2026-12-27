package daemon

import (
	"context"
	"errors"
	"io"
	"net"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type acceptStep struct {
	conn net.Conn
	err  error
}

type scriptedListener struct {
	net.Listener
	steps <-chan acceptStep
	ticks chan<- time.Time
}

func (l scriptedListener) Accept() (net.Conn, error) {
	l.ticks <- time.Now()
	s, ok := <-l.steps
	if !ok {
		return nil, net.ErrClosed
	}
	return s.conn, s.err
}

func (scriptedListener) Close() error { return nil }

func TestAcceptRetriesTemporaryError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		first, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		fatal := errors.New("fatal listener error")
		steps := make(chan acceptStep, 2)
		steps <- acceptStep{err: syscall.EMFILE}
		steps <- acceptStep{conn: first}
		ticks := make(chan time.Time, 3)
		served := make(chan net.Conn, 1)
		result := make(chan error, 1)
		go func() {
			result <- accept(ctx, scriptedListener{steps: steps, ticks: ticks}, nil,
				func(_ context.Context, conn net.Conn, _ *engine.Engine) { served <- conn })
		}()
		select {
		case conn := <-served:
			require.Same(t, first, conn)
		case err := <-result:
			t.Fatalf("accept stopped before serving: %v", err)
		}
		firstAt, retryAt := <-ticks, <-ticks
		require.Equal(t, 5*time.Millisecond, retryAt.Sub(firstAt))
		steps <- acceptStep{err: fatal}
		require.ErrorIs(t, <-result, fatal)
	})
}

func TestAcceptDropsConnectionsOverCap(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slots := make(connectionSlots, maxConnections)
		entered := make(chan struct{}, maxConnections)
		release := make(chan struct{})
		defer close(release)
		handle := func(context.Context, net.Conn, *engine.Engine) {
			entered <- struct{}{}
			<-release
		}
		for range maxConnections {
			conn, peer := net.Pipe()
			defer func() { _ = peer.Close() }()
			slots.dispatch(t.Context(), conn, nil, handle)
			<-entered
		}
		conn, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		require.NoError(t, peer.SetReadDeadline(time.Now().Add(time.Second)))
		slots.dispatch(t.Context(), conn, nil, handle)
		var one [1]byte
		_, err := peer.Read(one[:])
		require.ErrorIs(t, err, io.EOF)
		require.Empty(t, entered)
	})
}

func TestSlotsLeaveRoomForControlWhileRunsWait(t *testing.T) {
	slots := slotsFor(poolconfig.Capacity{MaxConcurrent: 1, MaxQueued: 64})
	assert.Equal(t, maxConnections+65, cap(slots))
}
