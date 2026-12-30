package mcp

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSetupGateRejectsAmbiguousOrUnboundedRequests(t *testing.T) {
	for _, in := range []agentStartInput{
		{RequireSetup: new("")},
		{RequireSetup: new("latest")},
		{RequireSetup: new("  ")},
		{SetupTimeoutSeconds: 1},
		{RequireSetup: new("one"), SetupTimeoutSeconds: -1},
		{RequireSetup: new("one"), SetupTimeoutSeconds: 301},
	} {
		_, err := setupGate(in.RequireSetup, in.SetupTimeoutSeconds)
		require.Error(t, err)
	}
	guard, err := setupGate(new("exact"), 300)
	require.NoError(t, err)
	require.Equal(t, 5*time.Minute, guard.Timeout)
	require.Equal(t, "exact", guard.Run)
}
