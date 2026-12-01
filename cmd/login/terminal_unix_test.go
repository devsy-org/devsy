//go:build !windows

package login

import (
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/creack/pty"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/term"
)

type passwordResult struct {
	secret string
	err    error
}

func openTerminal(t *testing.T) (master, slave *os.File, before *term.State) {
	t.Helper()
	master, slave, err := pty.Open()
	require.NoError(t, err)
	t.Cleanup(func() {
		_ = master.Close()
		_ = slave.Close()
	})
	before, err = term.GetState(int(slave.Fd()))
	require.NoError(t, err)
	return master, slave, before
}

func waitForRawMode(t *testing.T, fd int, before *term.State) {
	t.Helper()
	require.Eventually(t, func() bool {
		now, err := term.GetState(fd)
		return err == nil && *now != *before
	}, 3*time.Second, 5*time.Millisecond, "terminal never went raw")
}

// An interrupted readPassword returns while its reader goroutine is still
// blocked on the terminal. If the descriptors close first, that goroutine
// reads from and restores a descriptor number the next test has reused. A
// raw terminal and a newline wake the reader, and its restore of the original
// state shows that it has stopped touching the descriptor.
func waitForInterruptedReader(t *testing.T, master *os.File, fd int, before *term.State) {
	t.Helper()
	_, err := term.MakeRaw(fd)
	assert.NoError(t, err)
	_, err = master.WriteString("\n")
	assert.NoError(t, err)
	assert.Eventually(t, func() bool {
		now, err := term.GetState(fd)
		return err == nil && *now == *before
	}, 3*time.Second, 5*time.Millisecond, "the interrupted reader never stopped")
}

func TestReadPasswordRestoresTheTerminalAfterAnInterrupt(t *testing.T) {
	master, slave, before := openTerminal(t)
	fd := int(slave.Fd())
	t.Cleanup(func() { waitForInterruptedReader(t, master, fd, before) })
	done := make(chan passwordResult, 1)
	go func() {
		secret, err := readPassword(fd)
		done <- passwordResult{secret, err}
	}()
	waitForRawMode(t, fd, before)

	require.NoError(t, syscall.Kill(os.Getpid(), syscall.SIGINT))

	select {
	case got := <-done:
		require.ErrorIs(t, got.err, errInterrupted)
		after, err := term.GetState(fd)
		require.NoError(t, err)
		require.True(t, *after == *before, "terminal state was not restored")
	case <-time.After(3 * time.Second):
		t.Fatal("readPassword did not return after SIGINT")
	}
}

func TestReadPasswordReturnsTheLineAndRestoresTheTerminal(t *testing.T) {
	master, slave, before := openTerminal(t)
	fd := int(slave.Fd())
	done := make(chan passwordResult, 1)
	go func() {
		secret, err := readPassword(fd)
		done <- passwordResult{secret, err}
	}()
	waitForRawMode(t, fd, before)

	_, err := master.WriteString("hunter2\n")
	require.NoError(t, err)

	select {
	case got := <-done:
		require.NoError(t, got.err)
		require.Equal(t, "hunter2", got.secret)
		after, err := term.GetState(fd)
		require.NoError(t, err)
		require.True(t, *after == *before, "terminal state was not restored")
	case <-time.After(3 * time.Second):
		t.Fatal("readPassword did not return the line")
	}
}
