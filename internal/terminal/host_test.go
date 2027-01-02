//go:build !windows

package terminal

import (
	"net"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func readUntil(t *testing.T, conn net.Conn, want string) {
	t.Helper()
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	var got strings.Builder
	buf := make([]byte, 1024)
	for !strings.Contains(got.String(), want) {
		n, err := conn.Read(buf)
		require.NoError(t, err, got.String())
		got.Write(buf[:n])
	}
}

func TestHostKeepsTheShellForTheNextClient(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	listener, err := (&net.ListenConfig{}).Listen(t.Context(), "unix", path)
	require.NoError(t, err)
	done := make(chan error, 1)
	go func() { done <- serve(listener, exec.CommandContext(t.Context(), "/bin/sh")) }()

	first, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	require.NoError(t, writeFrame(first, frameData, []byte("kept=yes; echo re$((1+1))ady\n")))
	readUntil(t, first, "re2ady")
	require.NoError(t, first.Close())

	second, err := (&net.Dialer{}).DialContext(t.Context(), "unix", path)
	require.NoError(t, err)
	defer func() { _ = second.Close() }()
	readUntil(t, second, "re2ady")
	require.NoError(t, writeFrame(second, frameData, []byte("echo kept=$kept; exit\n")))
	readUntil(t, second, "kept=yes")
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("host did not end with its shell")
	}
}

func TestValidateName(t *testing.T) {
	require.NoError(t, ValidateName("agent-1"))
	for _, name := range []string{"", "../x", "a b", "-x", strings.Repeat("a", 41)} {
		assert.Error(t, ValidateName(name), name)
	}
}
