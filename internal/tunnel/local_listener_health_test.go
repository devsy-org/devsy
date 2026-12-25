package tunnel

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	testHealthInterval = 10 * time.Millisecond
	testHealthDeadline = 5 * time.Second
)

func TestLocalTunnel_HealthCheckBelowLimit(t *testing.T) {
	var calls atomic.Int32
	tun := newHealthTestTunnel(t, t.Context(), 18900, func(context.Context) error {
		if calls.Add(1) < healthCheckMaxFailures {
			return io.EOF
		}
		return nil
	})
	t.Cleanup(func() { _ = tun.Close() })

	requireHealthyListener(t, tun, func() bool { return calls.Load() >= 2*healthCheckMaxFailures })
}

func TestLocalTunnel_HealthCheckStopsAtLimit(t *testing.T) {
	var calls, cancellations atomic.Int32
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	tun := &LocalTunnel{
		ctx: ctx,
		cancel: func() {
			cancellations.Add(1)
			cancel()
		},
		healthCheckFunc: func(context.Context) error {
			calls.Add(1)
			return io.EOF
		},
		healthCheckInterval: testHealthInterval,
	}
	tun.wg.Add(1)
	go tun.healthCheck()

	exited := make(chan struct{})
	go func() {
		tun.wg.Wait()
		close(exited)
	}()
	requireHealthSignal(t, ctx.Done(), "health check did not cancel the tunnel")
	requireHealthSignal(t, exited, "health check kept running after cancelling the tunnel")
	require.EqualValues(t, healthCheckMaxFailures, calls.Load(), "health probe count")
	require.EqualValues(t, 1, cancellations.Load(), "health cancellation count")
}

func TestLocalTunnel_HealthCheckSuccessResetsFailures(t *testing.T) {
	var calls atomic.Int32
	tun := newHealthTestTunnel(t, t.Context(), 19000, func(context.Context) error {
		if calls.Add(1)%healthCheckMaxFailures != 0 {
			return io.EOF
		}
		return nil
	})
	t.Cleanup(func() { _ = tun.Close() })

	requireHealthyListener(t, tun, func() bool { return calls.Load() >= 3*healthCheckMaxFailures })
}

func TestLocalTunnel_HealthCheckStopsOnParentCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	var calls atomic.Int32
	probed := make(chan struct{})
	tun := newHealthTestTunnel(t, ctx, 19100, func(context.Context) error {
		if calls.Add(1) == 1 {
			close(probed)
		}
		return nil
	})
	requireHealthSignal(t, probed, "health check did not start")

	cancel()
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		_ = tun.Close()
	}()
	requireHealthSignal(t, closed, "Close did not return after parent cancellation")

	count := calls.Load()
	time.Sleep(3 * testHealthInterval)
	require.Equal(t, count, calls.Load(), "health probes continued after Close")
}

func TestWaitForListenerClosed_UnexpectedDialError(t *testing.T) {
	const childEnv = "DEVSY_TEST_LISTENER_DIAL_ERROR"
	if os.Getenv(childEnv) == "1" {
		waitForListenerClosed(t, "127.0.0.1:65536")
		return
	}

	exe, err := os.Executable()
	require.NoError(t, err)
	cmd := &exec.Cmd{
		Path: exe,
		Args: []string{
			exe,
			"-test.run=^TestWaitForListenerClosed_UnexpectedDialError$",
			"-test.timeout=5s",
		},
		Env: append(os.Environ(), childEnv+"=1"),
	}
	output, err := cmd.CombinedOutput()
	require.ErrorAs(t, err, new(*exec.ExitError))
	require.Contains(t, string(output), "listener dial failed before closure:")
}

func TestClassifyListenerDial(t *testing.T) {
	for _, tt := range []struct {
		name string
		err  error
		want listenerDialResult
	}{
		{name: "connected", want: listenerDialConnected},
		{name: "refused", err: syscall.ECONNREFUSED, want: listenerDialGone},
		{name: "reset", err: syscall.ECONNRESET, want: listenerDialGone},
		{name: "timeout", err: os.ErrDeadlineExceeded, want: listenerDialTimeout},
		{name: "unexpected", err: &net.AddrError{Err: "invalid port"}, want: listenerDialUnexpected},
		{name: "wrapped timeout", err: fmt.Errorf("wrapped: %w", os.ErrDeadlineExceeded), want: listenerDialUnexpected},
	} {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, classifyListenerDial(tt.err))
		})
	}
}

func newHealthTestTunnel(
	t *testing.T, ctx context.Context, port int, probe func(context.Context) error,
) *LocalTunnel {
	t.Helper()
	tun, err := NewLocalTunnel(ctx, LocalTunnelOptions{
		BasePort: port,
		DialFunc: func(context.Context) (io.ReadWriteCloser, error) {
			return nil, io.EOF
		},
		HealthCheckFunc:     probe,
		HealthCheckInterval: testHealthInterval,
	})
	require.NoError(t, err)
	return tun
}

func requireHealthyListener(t *testing.T, tun *LocalTunnel, probedEnough func() bool) {
	t.Helper()
	require.Eventually(t, func() bool {
		return probedEnough() || tun.ctx.Err() != nil
	}, testHealthDeadline, testHealthInterval)
	require.NoError(t, tun.ctx.Err(), "health check cancelled the tunnel")
	conn, err := net.DialTimeout("tcp", tun.Addr(), time.Second)
	require.NoError(t, err, "listener closed despite successful probes")
	_ = conn.Close()
}

func requireHealthSignal(t *testing.T, ch <-chan struct{}, message string) {
	t.Helper()
	timer := time.NewTimer(testHealthDeadline)
	defer timer.Stop()
	select {
	case <-ch:
	case <-timer.C:
		t.Fatal(message)
	}
}
