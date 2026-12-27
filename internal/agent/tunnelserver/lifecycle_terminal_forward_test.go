package tunnelserver

import (
	"errors"
	"fmt"
	"io"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/agent/tunnel"
	"github.com/stretchr/testify/require"
)

type forwarderStream struct {
	tunnel.Tunnel_LifecycleTerminalServer
	sent   []*tunnel.LifecycleTerminalResponse
	failAt int
	err    error
}

func (s *forwarderStream) Send(frame *tunnel.LifecycleTerminalResponse) error {
	s.sent = append(s.sent, frame)
	if len(s.sent) == s.failAt {
		return s.err
	}
	return nil
}

type forwarderUpstream struct {
	tunnel.Tunnel_LifecycleTerminalClient
	frames []*tunnel.LifecycleTerminalResponse
	err    error
	calls  int
}

func (u *forwarderUpstream) Recv() (*tunnel.LifecycleTerminalResponse, error) {
	u.calls++
	if u.calls <= len(u.frames) {
		return u.frames[u.calls-1], nil
	}
	return nil, u.err
}

type forwarderCase struct {
	name      string
	frames    int
	recvErr   error
	doneReady bool
	doneErr   error
	failAt    int
	wantErr   error
	wantSent  int
	wantCalls int
	doneLeft  int
}

func TestForwardTerminalResponses(t *testing.T) {
	recvErr := errors.New("receive failed")
	sendErr := errors.New("send failed")
	queuedErr := errors.New("queued")
	wrappedEOF := fmt.Errorf("wrap: %w", io.EOF)
	frames := []*tunnel.LifecycleTerminalResponse{{}, {}, {}}
	tests := []forwarderCase{
		{name: "ordered frames", frames: 3, recvErr: io.EOF, wantSent: 3, wantCalls: 4},
		{
			name: "EOF wins", recvErr: io.EOF, doneReady: true, doneErr: sendErr, wantCalls: 1,
			doneLeft: 1,
		},
		{name: "empty done", recvErr: recvErr, wantErr: recvErr, wantCalls: 1},
		{
			name: "send error wins", recvErr: recvErr, doneReady: true, doneErr: sendErr,
			wantErr: sendErr, wantCalls: 1,
		},
		{
			name: "nil send error", recvErr: recvErr, doneReady: true, wantErr: recvErr,
			wantCalls: 1,
		},
		{name: "wrapped EOF", recvErr: wrappedEOF, wantErr: wrappedEOF, wantCalls: 1},
		{
			name: "second send fails", frames: 3, recvErr: io.EOF, failAt: 2, wantErr: sendErr,
			doneReady: true, doneErr: queuedErr, wantSent: 2, wantCalls: 2, doneLeft: 1,
		},
		{
			name: "receive error after frames", frames: 2, recvErr: recvErr, wantErr: recvErr,
			wantSent: 2, wantCalls: 3,
		},
		{
			name: "pending send error after frames", frames: 2, recvErr: recvErr, doneReady: true,
			doneErr: sendErr, wantErr: sendErr, wantSent: 2, wantCalls: 3,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			forwarderRunCase(t, tt, frames, sendErr)
		})
	}
}

func forwarderRunCase(
	t *testing.T,
	tt forwarderCase,
	frames []*tunnel.LifecycleTerminalResponse,
	sendErr error,
) {
	t.Helper()
	stream := &forwarderStream{failAt: tt.failAt, err: sendErr}
	upstream := &forwarderUpstream{frames: frames[:tt.frames], err: tt.recvErr}
	done := make(chan error, 1)
	if tt.doneReady {
		done <- tt.doneErr
	}
	result := make(chan error, 1)
	go func() { result <- forwardTerminalResponses(stream, upstream, done) }()
	select {
	case err := <-result:
		require.True(t, tt.wantErr == err)
	case <-time.After(5 * time.Second):
		t.Fatal("forwarder blocked")
	}
	require.Len(t, stream.sent, tt.wantSent)
	for i, frame := range stream.sent {
		require.Same(t, frames[i], frame)
	}
	require.Equal(t, tt.wantCalls, upstream.calls)
	require.Len(t, done, tt.doneLeft)
	if tt.doneLeft > 0 {
		require.Same(t, tt.doneErr, <-done)
	}
}
