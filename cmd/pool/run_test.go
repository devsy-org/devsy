//go:build linux || darwin

package pool

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/require"
)

func TestPoolRunKeepsRequestConnectionOpen(t *testing.T) {
	socket := shortPoolSocket(t)
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", socket)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	result := make(chan error, 1)
	request := make(chan runRequest, 1)
	go serveRunTest(listener, request, result)
	ctx, stop := context.WithTimeout(t.Context(), 3*time.Second)
	defer stop()
	var out, errOut bytes.Buffer
	req := runRequest{
		Version:   1,
		Op:        "run",
		RequestID: "test-key",
		Agent:     runAgent{Argv: []string{"echo"}},
	}
	require.NoError(t, submitRun(ctx, socket, req, runOutput{&out, &errOut}))
	require.NoError(t, <-result)
	require.Equal(t, req, <-request)
	require.Equal(t, "out", out.String())
	require.Equal(t, "err", errOut.String())
}

func serveRunTest(listener net.Listener, request chan<- runRequest, result chan<- error) {
	conn, err := listener.Accept()
	if err != nil {
		result <- err
		return
	}
	defer func() { _ = conn.Close() }()
	result <- runTestReply(conn, request)
}

func runTestReply(conn net.Conn, request chan<- runRequest) error {
	if err := conn.SetDeadline(time.Now().Add(time.Second)); err != nil {
		return err
	}
	var req runRequest
	if err := json.NewDecoder(conn).Decode(&req); err != nil {
		return err
	}
	request <- req
	if err := conn.SetReadDeadline(time.Now().Add(30 * time.Millisecond)); err != nil {
		return err
	}
	_, err := conn.Read(make([]byte, 1))
	if !errors.Is(err, os.ErrDeadlineExceeded) {
		return errors.Join(errors.New("run closed its write side before the result"), err)
	}
	_, err = io.WriteString(conn, `{"type":"accepted"}
{"type":"stdout","data":"b3V0"}
{"type":"stderr","data":"ZXJy"}
{"type":"exit","code":0}
`)
	return err
}

func shortPoolSocket(t *testing.T) string {
	t.Helper()
	return filepath.Join(shortPoolTemp(t), "run.sock")
}

func TestPoolRunTerminalResult(t *testing.T) {
	for _, tc := range []struct {
		wire string
		code int
	}{
		{`{"type":"exit","code":7}` + "\n", 7},
		{`{"type":"exit","code":124}` + "\n", 124},
		{`{"type":"exit","code":130}` + "\n", 130},
	} {
		err := (runOutput{io.Discard, io.Discard}).readFrames(bytes.NewBufferString(tc.wire))
		status, ok := errors.AsType[*workspace.CommandExitError](err)
		require.True(t, ok, "%v", err)
		require.Equal(t, tc.code, status.Code)
	}
}
