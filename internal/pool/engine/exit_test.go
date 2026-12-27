package engine

import (
	"encoding/json"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/require"
)

func TestReplayLegacySessionDoesNotReportSuccess(t *testing.T) {
	const legacy = `{"v":1,"id":"p-pool-aaaaaaaaaa","pool":"pool","state":"deleted",` +
		`"reason":"completed","created":"2026-11-25T12:00:00Z",` +
		`"updated":"2026-11-25T12:01:00Z","end_reason":"completed","ended_at":"2026-11-25T12:01:00Z"}`
	var s session.Session
	require.NoError(t, json.Unmarshal([]byte(legacy), &s))
	require.Nil(t, s.ExitCode)
	require.Equal(t, 1, ReplayExitCode(s))
	s.EndReason = string(EndJobTimeout)
	require.Equal(t, 124, ReplayExitCode(s))
	s.EndReason = string(EndInterrupted)
	require.Equal(t, 130, ReplayExitCode(s))
	code := 0
	s.ExitCode = &code
	require.Zero(t, ReplayExitCode(s))
}
