package mcp

import (
	"testing"

	"github.com/devsy-org/devsy/internal/agenttask"
	"github.com/stretchr/testify/require"
)

const (
	logTaskName  = "fix"
	logEnd       = "last"
	logWorkspace = "ws"
)

func TestRecentAgentOutput(t *testing.T) {
	for _, tc := range []struct {
		name, data, want string
		offset           int64
		truncated        bool
	}{
		{"empty", "", "", 0, false},
		{"exact", "four", "four", 4, false},
		{"earlier bytes", logEnd, logEnd, 8, true},
		{"concurrent output", "firstlast", logEnd, 9, true},
		{"partial rune", "界xyz", "xyz", 6, true},
		{"control", "a\x1bb", "a?b", 3, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			poll := &agenttask.PollResult{
				State: &agenttask.State{
					Name:   logTaskName,
					Turn:   3,
					Status: agenttask.StatusRunning,
				},
				Offset: tc.offset,
				Data:   []byte(tc.data),
			}
			got := recentAgentOutput(logWorkspace, poll, 4)
			require.Equal(t, agentLogsOutput{
				Workspace: logWorkspace,
				Name:      logTaskName,
				Status:    agenttask.StatusRunning,
				Turn:      3,
				Logs:      tc.want,
				Truncated: tc.truncated,
			}, got)
		})
	}
}

func TestAgentLogsRequiresNamedTask(t *testing.T) {
	for _, input := range []agentLogsInput{
		{Workspace: logWorkspace},
		{Name: logTaskName},
		{Workspace: "-bad", Name: logTaskName},
		{Workspace: logWorkspace, Name: "-bad"},
		{Workspace: logWorkspace, Name: logTaskName, MaxBytes: -1},
	} {
		_, err := (&ServeCmd{}).agentLogs(t.Context(), input)
		require.Error(t, err)
	}
}
