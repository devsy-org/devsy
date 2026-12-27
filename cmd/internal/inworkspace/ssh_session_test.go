//go:build !windows

package inworkspace

import (
	"context"
	"io"
	"net"
	"os"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/resume"
	"github.com/stretchr/testify/require"
)

const testSessionID = "00112233445566778899aabbccddeeff"

type echoServer struct{}

func (echoServer) Serve(listener net.Listener) error {
	conn, err := listener.Accept()
	if err != nil {
		return err
	}
	_, _ = io.Copy(conn, conn)
	_ = conn.Close()
	_, err = listener.Accept()
	return err
}

func (echoServer) ListenAndServe() error            { return nil }
func (echoServer) Shutdown(_ context.Context) error { return nil }

func startTestSessionHost(
	t *testing.T,
	grace time.Duration,
) (path string, done <-chan error) {
	t.Helper()
	//nolint:usetesting // t.TempDir is too long for a unix socket path
	dir, err := os.MkdirTemp("/tmp", "devsy-session-test")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	t.Setenv("TMPDIR", dir)

	cmd := &sshServerCmd{session: testSessionID, sessionGrace: grace}
	ended := make(chan error, 1)
	go func() { ended <- cmd.hostSession(t.Context(), echoServer{}) }()

	path, err = sessionSocketPath(testSessionID)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, statErr := os.Stat(path)
		return statErr == nil
	}, 5*time.Second, 10*time.Millisecond)
	return path, ended
}

func attachTestClient(t *testing.T, client *resume.Stream, path string) net.Conn {
	t.Helper()
	var conn net.Conn
	require.Eventually(t, func() bool {
		var err error
		conn, err = dialSession(path)
		return err == nil
	}, 5*time.Second, 10*time.Millisecond)
	go func() { _ = client.Attach(conn) }()
	return conn
}

func TestSessionHostKeepsTheSessionAcrossTransports(t *testing.T) {
	path, done := startTestSessionHost(t, time.Minute)
	client := resume.NewStream(resume.Options{})

	first := attachTestClient(t, client, path)
	_, err := client.Write([]byte("before"))
	require.NoError(t, err)
	got := make([]byte, 6)
	_, err = io.ReadFull(client, got)
	require.NoError(t, err)
	require.Equal(t, "before", string(got))

	require.NoError(t, first.Close())
	_, err = client.Write([]byte("during"))
	require.NoError(t, err)

	attachTestClient(t, client, path)
	_, err = io.ReadFull(client, got)
	require.NoError(t, err)
	require.Equal(t, "during", string(got))

	require.NoError(t, client.Close())
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("session host did not end after the client closed the session")
	}
	_, statErr := os.Stat(path)
	require.ErrorIs(t, statErr, os.ErrNotExist)
}

func TestSessionHostEndsWhenNobodyComesBack(t *testing.T) {
	_, done := startTestSessionHost(t, 200*time.Millisecond)
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(10 * time.Second):
		t.Fatal("session host kept waiting past its limit")
	}
}

func TestSessionSocketPathRejectsBadIDs(t *testing.T) {
	for _, id := range []string{"", "../x", "ABCDEF0123456789", "abc"} {
		_, err := sessionSocketPath(id)
		require.Error(t, err, id)
	}
}

func TestSessionHostArgsReplaceTheNewFlag(t *testing.T) {
	got := sessionHostArgs([]string{"ssh-server", "--session", "x", "--session-new"})
	require.Equal(t, []string{"ssh-server", "--session", "x", "--session-host"}, got)
}
