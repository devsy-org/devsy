package compare

import (
	"io"
	"os"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFailureReasonTakesTheErrorLine(t *testing.T) {
	tail := &tailWriter{}
	tail.record(true)
	_, _ = tail.Write([]byte("starting\nError: no default provider found\nexit\n"))
	if got := tail.failureReason(); got != "no default provider found" {
		t.Fatalf("reason = %q", got)
	}
}

func TestMissingAgentIsNamed(t *testing.T) {
	got := Agent{Name: "claude"}.exited(exitCommandNotFound)
	want := "agent not installed in this workspace (command not found)"
	if got.state != StateFailed || got.text != want {
		t.Fatalf("outcome = %+v", got)
	}
}

func TestCandidateProvidersSurviveFollowUpAndCleanup(t *testing.T) {
	const machineProvider = "machine"
	f := newFixture(t)
	alternate := &localWorkspaces{dirs: map[string]string{}}
	f.runner.Workspaces = func(provider string) batch.Workspaces {
		switch provider {
		case "container":
			return f.workspaces
		case machineProvider:
			return alternate
		default:
			panic("unexpected provider: " + provider)
		}
	}
	opts := f.options(
		Agent{Name: "plain", Command: noop},
		Agent{
			Name:        "ask",
			Command:     `read -r answer || exit 3; echo "$answer" > answer.txt`,
			WaitingExit: 3,
		},
		Agent{Name: "retry", Command: "exit 1"},
	)
	opts.Provider = "container"
	c, err := New("placement", opts)
	require.NoError(t, err)
	state(t, c, "ask").Provider = machineProvider
	state(t, c, "retry").Provider = machineProvider
	require.NoError(t, f.runner.Run(t.Context(), c))
	require.Equal(t, StateUnchanged, state(t, c, "plain").State)
	require.Equal(t, 1, f.workspaces.ups)
	require.Equal(t, 2, alternate.ups)

	loaded, err := f.runner.Store.Load(c.Name)
	require.NoError(t, err)
	ask := state(t, loaded, "ask")
	require.NoError(t, f.runner.Answer(t.Context(), loaded, ask, "left"))
	diff, err := f.runner.Store.Diff(t.Context(), loaded, ask, nil)
	require.NoError(t, err)
	assert.Contains(t, diff, "+left")

	f.runner.RetryFailed = true
	require.NoError(t, f.runner.Run(t.Context(), loaded))
	assert.Equal(t, 1, f.workspaces.ups)
	assert.Equal(t, 3, alternate.ups)
	require.NoError(t, f.runner.Delete(t.Context(), loaded, io.Discard))
	plain, retry := state(t, loaded, "plain").Workspace, state(t, loaded, "retry").Workspace
	assert.Equal(t, []string{plain, plain, plain}, f.workspaces.deleted)
	assert.ElementsMatch(t, []string{
		ask.Workspace, ask.Workspace, ask.Workspace,
		retry, retry, retry, retry, retry,
	}, alternate.deleted)
	_, err = f.runner.Store.Load(c.Name)
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestFailureReasonReadsRealUpOutput(t *testing.T) {
	output, err := os.ReadFile("testdata/up-failed-json.log")
	if err != nil {
		t.Fatal(err)
	}
	tail := &tailWriter{}
	tail.record(true)
	_, _ = tail.Write(output)
	reason := tail.failureReason()
	if !strings.HasPrefix(reason, "start workspace: build image: ") ||
		!strings.HasSuffix(reason, "requested access to the resource is denied") {
		t.Fatalf("reason = %q", reason)
	}
}
