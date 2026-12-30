package goal

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestWorkspaceWriterUsesTheQuestionFromWait(t *testing.T) {
	f, task := newSourceFixture(t)
	task.Agent = "echo last-line; exit 10"
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	require.Equal(t, "Which format?", record.Question)
	require.Equal(t, 1, record.Spent.AgentRuns)
	require.Equal(
		t,
		"last-line\n",
		f.read(filepath.Join(record.EvidenceDir, "attempt-1", "agent.log")),
	)
}

func TestWaitQuestionTakesPrecedenceOverProcessExit(t *testing.T) {
	s := session{workspace: "writer", l: &loop{}}
	raw := []byte(`{"workspace":"writer","name":"write","status":"waiting",
		"exitCode":0,"question":"Apply?","lastOutput":"later"}`)
	task, err := s.observedTask(raw, "write", result{Exit: 1})
	require.NoError(t, err)
	require.Equal(
		t,
		agentResult{Exit: agentAskExit, Said: "Apply?", Asked: true},
		s.l.taskResult(task),
	)
}

func TestWriterRejectsUnusableWaitObservations(t *testing.T) {
	s := session{workspace: "writer"}
	for _, tc := range []struct {
		name string
		data string
		exit int
	}{
		{"no observation", "", 1},
		{"another workspace", `{"workspace":"other","name":"write","status":"done"}`, 0},
		{"another task", `{"workspace":"writer","name":"plan","status":"done"}`, 0},
		{"still running", `{"workspace":"writer","name":"write","status":"running"}`, 1},
		{"command failed", `{"workspace":"writer","name":"write","status":"done"}`, 1},
		{"failed on success", `{"workspace":"writer","name":"write","status":"failed"}`, 0},
		{"not reachable", `{"workspace":"writer","name":"write","status":"done","unreachable":"offline"}`, 0},
		{"multiple results", `{"workspace":"writer","name":"write","status":"done"} {}`, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := s.observedTask([]byte(tc.data), "write", result{Exit: tc.exit})
			require.ErrorContains(t, err, "no matching final task")
		})
	}
}
