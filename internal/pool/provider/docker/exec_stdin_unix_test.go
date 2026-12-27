//go:build !windows

package docker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/pkg/stdcopy"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

type inputExec struct {
	conn net.Conn
	opts container.ExecOptions
	info container.ExecInspect
}

func (c *inputExec) ContainerExecCreate(
	_ context.Context, _ string, opts container.ExecOptions,
) (container.ExecCreateResponse, error) {
	c.opts = opts
	return container.ExecCreateResponse{ID: "exec-id"}, nil
}

func (c *inputExec) ContainerExecAttach(
	context.Context, string, container.ExecAttachOptions,
) (types.HijackedResponse, error) {
	return types.HijackedResponse{Conn: c.conn, Reader: bufio.NewReader(c.conn)}, nil
}

func (c *inputExec) ContainerExecInspect(context.Context, string) (container.ExecInspect, error) {
	return c.info, nil
}

func TestDockerStdinCanaryAndEOF(t *testing.T) {
	for _, fail := range []bool{false, true} {
		testDockerStdin(t, fail)
	}
}

func testDockerStdin(t *testing.T, fail bool) {
	t.Helper()
	const prompt = "prompt canary"
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = ln.Close() }()
	conn, err := (&net.Dialer{}).DialContext(t.Context(), "tcp", ln.Addr().String())
	require.NoError(t, err)
	defer func() { _ = conn.Close() }()
	peer, err := ln.Accept()
	require.NoError(t, err)
	defer func() { _ = peer.Close() }()
	got := make(chan string, 1)
	go func() {
		defer func() { _ = peer.Close() }()
		data, readErr := io.ReadAll(peer)
		if readErr == nil {
			got <- string(data)
			_, _ = stdcopy.NewStdWriter(peer, stdcopy.Stdout).Write([]byte("output"))
		}
		close(got)
	}()
	client := &inputExec{conn: conn, info: container.ExecInspect{Pid: 42, ExitCode: 1}}
	if fail {
		client.info.Pid = 0
	}
	req := StreamRequest{
		Argv:  []string{"agent"},
		Env:   []string{"SECRET=env canary"},
		Stdin: []byte(prompt),
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	result, err := runEngineExec(ctx, client, "workspace", req)
	require.Equal(t, prompt, <-got)
	require.True(t, client.opts.AttachStdin)
	require.Equal(t, req.Argv, client.opts.Cmd)
	require.Equal(t, req.Env, client.opts.Env)
	require.Equal(t, "output", string(result.Stdout))
	if fail {
		require.ErrorContains(t, err, "did not report a completed process")
		require.Zero(t, result.ExitCode)
	} else {
		require.NoError(t, err)
		require.Equal(t, 1, result.ExitCode)
	}
}

func TestDockerCancelReleasesBlockedStdin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		conn, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			_, err := runEngineExec(ctx, &inputExec{conn: conn}, "workspace",
				StreamRequest{Stdin: []byte("blocked")})
			done <- err
		}()
		synctest.Wait()
		cancel()
		require.ErrorIs(t, <-done, context.Canceled)
	})
}

type failingExecWrite struct {
	net.Conn
	err      error
	closeErr error
}

func (c failingExecWrite) Write([]byte) (int, error) { return 0, c.err }

func (c failingExecWrite) CloseWrite() error { return c.closeErr }

func TestDockerStdinWriterOutcomes(t *testing.T) {
	const canary = "private-prompt-and-env"
	for _, tc := range []struct {
		name               string
		write, close, want error
	}{
		{name: "EIO", write: fmt.Errorf("%s: %w", canary, unix.EIO), want: unix.EIO},
		{name: "zero bytes", want: io.ErrShortWrite},
		{name: "uncancelled exec", write: context.Canceled, want: context.Canceled},
		{name: "half close", write: unix.EPIPE, close: unix.EIO, want: unix.EIO},
		{name: "ENOTCONN on write", write: unix.ENOTCONN},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn, peer := net.Pipe()
			require.NoError(t, peer.Close())
			client := &inputExec{
				conn: failingExecWrite{Conn: conn, err: tc.write, closeErr: tc.close},
				info: container.ExecInspect{Pid: 42, ExitCode: 7},
			}
			out, err := runEngineExec(t.Context(), client, "workspace", StreamRequest{
				Stdin: []byte(canary), Env: []string{"SECRET=" + canary},
			})
			if tc.want == nil {
				require.NoError(t, err)
				require.Equal(t, 7, out.ExitCode)
				return
			}
			require.ErrorIs(t, err, tc.want)
			require.ErrorContains(t, err, "exec stdin")
			require.NotContains(t, err.Error(), canary)
		})
	}
}

func TestDockerStdinClosureDoesNotMaskTruncatedOutput(t *testing.T) {
	conn, peer := net.Pipe()
	frame := testExecFrame(1, "output")
	go func() {
		defer func() { _ = peer.Close() }()
		_, _ = peer.Write(frame[:len(frame)-1])
	}()
	client := &inputExec{
		conn: failingExecWrite{Conn: conn, err: unix.EPIPE},
		info: container.ExecInspect{Pid: 42, ExitCode: 7},
	}
	out, err := runEngineExec(
		t.Context(),
		client,
		"workspace",
		StreamRequest{Stdin: []byte("input")},
	)
	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
	require.Zero(t, out.ExitCode)
}

func TestDockerStdinClosureRequiresCompletedInspect(t *testing.T) {
	conn, peer := net.Pipe()
	require.NoError(t, peer.Close())
	client := &inputExec{
		conn: failingExecWrite{Conn: conn, err: errors.New("use of closed network connection")},
		info: container.ExecInspect{Running: true, Pid: 42},
	}
	_, err := runEngineExec(t.Context(), client, "workspace", StreamRequest{Stdin: []byte("input")})
	require.ErrorContains(t, err, "did not report a completed process")
}

func TestEmptyDockerStdinLeavesInputDisconnected(t *testing.T) {
	conn, peer := net.Pipe()
	require.NoError(t, peer.Close())
	client := &inputExec{conn: conn, info: container.ExecInspect{Pid: 42}}
	_, err := runEngineExec(t.Context(), client, "workspace", StreamRequest{Stdin: []byte{}})
	require.NoError(t, err)
	require.False(t, client.opts.AttachStdin)
}

type watchedExecWrite struct {
	net.Conn
	started chan struct{}
	done    chan error
}

func (c watchedExecWrite) Write(data []byte) (int, error) {
	close(c.started)
	n, err := c.Conn.Write(data)
	c.done <- err
	return n, err
}

func (c watchedExecWrite) CloseWrite() error {
	return c.Conn.(*net.UnixConn).CloseWrite()
}

func TestDockerStdinCompleteExecWithoutReadingPrompt(t *testing.T) {
	for _, halfClose := range []bool{false, true} {
		testExecWithoutReadingPrompt(t, halfClose)
	}
}

func testExecWithoutReadingPrompt(t *testing.T, halfClose bool) {
	t.Helper()
	conn, peer := stdinSocketPair(t)
	require.NoError(t, conn.SetWriteBuffer(4096))
	write := watchedExecWrite{conn, make(chan struct{}), make(chan error, 1)}
	client := &inputExec{conn: write, info: container.ExecInspect{Pid: 42, ExitCode: 7}}
	const canary = "private-prompt-and-env"
	req := StreamRequest{
		Stdin: bytes.Repeat([]byte{42}, provider.MaxExecStdin),
		Env:   []string{"SECRET=" + canary},
	}
	copy(req.Stdin, canary)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	var out provider.ExecResult
	go func() {
		var err error
		out, err = runEngineExec(ctx, client, "workspace", req)
		done <- err
	}()
	<-write.started
	if halfClose {
		require.NoError(t, peer.CloseWrite())
	} else {
		require.NoError(t, peer.Close())
	}
	err := <-done
	if err != nil {
		require.NotContains(t, err.Error(), canary)
	}
	require.NoError(t, err)
	require.Equal(t, 7, out.ExitCode)
	require.Len(t, write.done, 1)
	require.Error(t, <-write.done)
}

func stdinSocketPair(t *testing.T) (*net.UnixConn, *net.UnixConn) {
	t.Helper()
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM, 0)
	require.NoError(t, err)
	open := func(fd int) *net.UnixConn {
		file := os.NewFile(uintptr(fd), "exec-attachment")
		defer func() { require.NoError(t, file.Close()) }()
		conn, err := net.FileConn(file)
		require.NoError(t, err)
		t.Cleanup(func() { _ = conn.Close() })
		return conn.(*net.UnixConn)
	}
	return open(fds[0]), open(fds[1])
}
