//go:build linux

package ghfixture

import (
	"os/exec"
	"syscall"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestPendingWaitTimeoutReapsKilledProcess(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "/bin/sleep", "30")
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, cmd.Start())
	cleanupFailed := false
	p := &pendingCommand{
		cmd:                  cmd,
		done:                 make(chan error, 1),
		reportCleanupFailure: func() { cleanupFailed = true },
	}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(p.stop)

	require.False(t, p.wait(0))
	require.True(t, p.joined)
	require.False(t, cleanupFailed)
	require.False(t, p.join())
}

func TestPendingReapKeepsTimeoutAndReportsUnexpectedResult(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "late success"},
		{name: "unexpected wait error", err: exec.ErrWaitDelay},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cleanupFailed := false
			p := &pendingCommand{
				done:                 make(chan error, 1),
				reportCleanupFailure: func() { cleanupFailed = true },
			}
			p.done <- tc.err

			p.reapAfterKill()

			require.True(t, p.joined)
			require.Equal(t, tc.err != nil, cleanupFailed)
			require.False(t, p.join())
		})
	}
}
