//go:build !windows

package workspace

import (
	"syscall"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/resume"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSignalEndsTheSessionWithItsExitCode(t *testing.T) {
	stream := resume.NewStream(resume.Options{})
	codes := make(chan int, 1)
	stop := closeSessionOnSignal(stream, func() {}, func(code int) { codes <- code })
	defer stop()

	require.NoError(t, syscall.Kill(syscall.Getpid(), syscall.SIGHUP))

	select {
	case code := <-codes:
		assert.Equal(t, 129, code)
	case <-time.After(2 * resumeCloseLimit):
		t.Fatal("the signal did not end the session")
	}
}
