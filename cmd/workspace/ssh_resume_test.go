package workspace

import (
	"context"
	"os"
	"syscall"
	"testing"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMissingSessionOnFirstAttemptFallsBackToPlainConnection(t *testing.T) {
	session := &stdioResume{}

	require.ErrorIs(t, session.sessionGone(), errResumeUnsupported)

	_, _, gone := session.state()
	assert.False(t, gone)
}

func TestMissingSessionAfterAttachIsLost(t *testing.T) {
	session := &stdioResume{started: true}

	require.ErrorIs(t, session.sessionGone(), clierr.ErrConnectionLost)

	_, _, gone := session.state()
	assert.True(t, gone)
}

func TestEachAttemptHasItsOwnSignals(t *testing.T) {
	stale, current := newAttemptState(), newAttemptState()
	ctx := withAttempt(t.Context(), stale)

	attemptFrom(ctx).markAttached()
	attemptFrom(ctx).markAttached()
	attemptFrom(ctx).markDetached()

	assert.True(t, wasClosed(stale.attached))
	assert.False(t, wasClosed(current.attached))
	assert.False(t, wasClosed(current.detached))
	assert.NotPanics(t, func() { attemptFrom(context.Background()).markDetached() })
}

func TestInterruptedSessionDoesNotReportSuccess(t *testing.T) {
	assert.Equal(t, 130, signalExitCode(os.Interrupt))
	assert.Equal(t, 143, signalExitCode(syscall.SIGTERM))
}
