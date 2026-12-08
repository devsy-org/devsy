package gateway

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestCallControlStopsWhenContextEndsAfterConnect(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	go func() {
		buf := make([]byte, 4096)
		_, _ = server.Read(buf) // take the request, never answer
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()

	start := time.Now()
	_, err := callControl(ctx, client, ControlRequest{Op: OpStatus, GatewayID: "x"})

	require.Error(t, err)
	// The context and the pipe share one deadline, so either timer may fire first.
	var netErr net.Error
	require.True(t,
		errors.Is(err, context.DeadlineExceeded) ||
			(errors.As(err, &netErr) && netErr.Timeout()),
		"want a deadline or net timeout error, got %v", err)
	require.Less(t, time.Since(start), 5*time.Second, "the I/O timeout is 15s")
}

func TestCallControlInterruptsOnCancel(t *testing.T) {
	client, server := net.Pipe()
	defer func() { _ = server.Close() }()
	go func() {
		buf := make([]byte, 4096)
		_, _ = server.Read(buf)
	}()
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)

	_, err := callControl(ctx, client, ControlRequest{Op: OpStatus, GatewayID: "x"})

	require.ErrorIs(t, err, context.Canceled)
}

func TestCallControlReturnsServerRefusal(t *testing.T) {
	client, server := net.Pipe()
	go func() {
		defer func() { _ = server.Close() }()
		buf := make([]byte, 4096)
		_, _ = server.Read(buf)
		writeControl(server, ControlResponse{Error: "nope"})
	}()

	resp, err := callControl(context.Background(), client, ControlRequest{Op: OpStatus})

	require.EqualError(t, err, "nope")
	require.False(t, resp.OK)
	require.False(t, errors.Is(err, context.Canceled))
}
