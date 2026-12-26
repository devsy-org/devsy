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
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/stretchr/testify/assert"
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
	require.NoError(t, submitRun(ctx, socket, req, runOutput{stdout: &out, stderr: &errOut}))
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
		out := runOutput{stdout: io.Discard, stderr: io.Discard}
		err := out.readFrames(bytes.NewBufferString(tc.wire))
		status, ok := errors.AsType[*workspace.CommandExitError](err)
		require.True(t, ok, "%v", err)
		require.Equal(t, tc.code, status.Code)
	}
}

func TestPatchFramesAreSaved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "changes.patch")
	out := runOutput{stdout: io.Discard, stderr: io.Discard, patch: &patchFile{path: path}}
	wire := `{"type":"patch","data":"b25l"}
{"type":"patch","data":"dHdv"}
{"type":"exit","code":2}
`
	err := out.patch.save(out.readFrames(bytes.NewBufferString(wire)))
	var exit *workspace.CommandExitError
	require.ErrorAs(t, err, &exit)
	got, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	assert.Equal(t, "onetwo", string(got))
}

func TestMissingPatchIsAnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "changes.patch")
	for wire, want := range map[string]string{
		`{"type":"exit","code":0}`: "no patch",
		`{"type":"patch_error","message":"too large"}` + "\n" + `{"type":"exit","code":0}`: "too large",
	} {
		out := runOutput{stdout: io.Discard, stderr: io.Discard, patch: &patchFile{path: path}}
		err := out.patch.save(out.readFrames(bytes.NewBufferString(wire + "\n")))
		require.ErrorContains(t, err, want)
		assert.NoFileExists(t, path)
	}
}

func TestRefusedRunCarriesTheDaemonCode(t *testing.T) {
	frame := `{"type":"error","code":"pool_full","message":"pool capacity is full"}`
	err := runOutput{}.readFrames(strings.NewReader(frame + "\n"))
	var cliErr *clierr.CLIError
	require.ErrorAs(t, err, &cliErr)
	require.Equal(t, clierr.Code("pool_full"), cliErr.Code)
	require.EqualError(t, err, "pool run: pool_full: pool capacity is full")
}
