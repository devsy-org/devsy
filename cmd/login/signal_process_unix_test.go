//go:build !windows

package login

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	signalHelperEnv = "DEVSY_LOGIN_SIGNAL_HELPER"
	orgsMarker      = "marker:orgs-request"
	logoutMarker    = "marker:logout-request"
	helperGaveUp    = 3

	// The assertion is the signal that ended the child, not how fast it died. Without
	// the fix the child gives up on its own after revokeTimeout and exits with
	// helperGaveUp, so a slow runner cannot turn that into a pass.
	exitDeadline = 30 * time.Second
)

// TestSignalHelperProcess is the child of the test below. It signs in against a
// gateway that holds the org listing and the logout request open, and reports
// each request on stdout so the parent knows when to send a signal.
func TestSignalHelperProcess(t *testing.T) {
	if os.Getenv(signalHelperEnv) == "" {
		return
	}
	gateway := httptest.NewServer(http.HandlerFunc(serveHeldRequests))
	cmd := &Cmd{
		In:     strings.NewReader(userEmail + "\n" + probeSecret + "\n"),
		Out:    io.Discard,
		ErrOut: io.Discard,
		Store:  &fakeStore{},
	}
	_ = cmd.Run(context.Background(), gateway.URL)
	os.Exit(helperGaveUp)
}

func announce(marker string) { _, _ = fmt.Fprintln(os.Stdout, marker) }

func serveHeldRequests(w http.ResponseWriter, r *http.Request) {
	switch r.URL.Path {
	case "/v1/auth/login":
		_, _ = w.Write([]byte(`{"token":"` + probeSession +
			`","expires_at":"2030-01-02T03:04:05Z","user_id":"u1"}`))
	case "/v1/orgs":
		announce(orgsMarker)
		<-r.Context().Done()
	case "/v1/auth/logout":
		announce(logoutMarker)
		select {
		case <-r.Context().Done():
		case <-time.After(10 * time.Second):
		}
	}
}

func TestSecondInterruptEndsTheProcessWhileTheNewSessionIsBeingEnded(t *testing.T) {
	if signal.Ignored(os.Interrupt) {
		t.Skip(
			"SIGINT is ignored here, as in a shell background job, so the child cannot be ended by it",
		)
	}
	exe, err := os.Executable()
	require.NoError(t, err)
	child := exec.Command(
		exe, "-test.run=^TestSignalHelperProcess$",
	) // #nosec G204 -- re-exec this test binary with a fixed helper selector
	child.Env = append(os.Environ(), signalHelperEnv+"=1")
	stdout := &lockedBuffer{}
	child.Stdout, child.Stderr = stdout, stdout
	require.NoError(t, child.Start())
	exited := make(chan error, 1)
	go func() { exited <- child.Wait() }()
	t.Cleanup(func() { _ = child.Process.Kill() })

	waitForMarker(t, stdout, orgsMarker)
	require.NoError(t, child.Process.Signal(os.Interrupt))
	waitForMarker(t, stdout, logoutMarker)
	require.NoError(t, child.Process.Signal(os.Interrupt))

	select {
	case err := <-exited:
		var exitErr *exec.ExitError
		require.ErrorAs(t, err, &exitErr, "output: %s", stdout.String())
		status, ok := exitErr.Sys().(syscall.WaitStatus)
		require.True(t, ok)
		require.True(t, status.Signaled(), "the process must die from the second interrupt")
		require.Equal(t, syscall.SIGINT, status.Signal())
	case <-time.After(exitDeadline):
		t.Fatalf("the process survived the second interrupt; output: %s", stdout.String())
	}
}

func waitForMarker(t *testing.T, out *lockedBuffer, marker string) {
	t.Helper()
	require.Eventually(t, func() bool {
		return strings.Contains(out.String(), marker)
	}, 5*time.Second, 5*time.Millisecond, "child never reached %s; output: %s", marker, out.String())
}
