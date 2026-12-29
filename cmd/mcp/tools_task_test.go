package mcp

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/task"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDetachedUpArgs(t *testing.T) {
	args, err := detachedUpArgs(
		&flags.GlobalFlags{Context: "work", Provider: "docker"},
		createInput{Source: "/tmp/project", Name: "one"},
	)

	require.NoError(t, err)
	assert.Equal(t, []string{
		"workspace", "up", "/tmp/project", "--id=one", "--provider=docker", "--context=work",
		"--ide=none", "--result-format=json", "--require-trust", "--detach",
	}, args)
}

func TestDetachedUpArgsPrefixedSource(t *testing.T) {
	args, err := detachedUpArgs(&flags.GlobalFlags{}, createInput{Source: "git:https://x.test/r"})

	require.NoError(t, err)
	assert.Equal(t, "--source=git:https://x.test/r", args[2])
}

func TestDetachedUpArgsRejectsFlagLikeValues(t *testing.T) {
	for _, in := range []createInput{{Source: "--recreate"}, {Source: "x", Name: "-y"}} {
		_, err := detachedUpArgs(&flags.GlobalFlags{}, in)

		assert.ErrorContains(t, err, "must not start with")
	}
}

func TestParseTaskSubmission(t *testing.T) {
	got, err := parseTaskSubmission("noise\n" + `{"kind":"task","id":"abc","runId":"r1"}` + "\n")

	require.NoError(t, err)
	assert.Equal(t, taskSubmitted{TaskID: "abc", RunID: "r1"}, got)

	_, err = parseTaskSubmission(`{"kind":"error","message":"nope"}`)
	assert.Error(t, err)
}

func TestNewTaskStatusOutput(t *testing.T) {
	start := time.Unix(1000, 0)
	running := &task.State{ID: "a", RunID: "run-a", Status: task.StatusRunning, StartedAt: start}
	failed := &task.State{
		ID: "b", Status: task.StatusFailed, Error: "boom",
		StartedAt: start, UpdatedAt: start.Add(5 * time.Second),
	}

	runningOutput := newTaskStatusOutput(running, start.Add(90*time.Second))
	assert.Equal(t, 90, runningOutput.ElapsedSeconds)
	assert.Equal(t, "run-a", runningOutput.RunID)
	got := newTaskStatusOutput(failed, start.Add(time.Hour))
	assert.True(t, got.Done)
	assert.Equal(t, 5, got.ElapsedSeconds)
	assert.Equal(t, "boom", got.Error)
}

func TestTailFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	require.NoError(t, os.WriteFile(path, []byte("0123456789"), 0o600))

	got, truncated, err := tailFile(path, 4)
	require.NoError(t, err)
	assert.Equal(t, "6789", got)
	assert.True(t, truncated)

	got, truncated, err = tailFile(path+".missing", 4)
	require.NoError(t, err)
	assert.Empty(t, got)
	assert.False(t, truncated)
}

func TestTailFileDropsCutStatusEvent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "log")
	status := `{"kind":"status","phase":"ready"}` + "\n"
	require.NoError(t, os.WriteFile(path, []byte("build\n"+status+status), 0o600))

	got, truncated, err := tailFile(path, int64(len(status)+10))
	require.NoError(t, err)
	assert.Equal(t, status, got)
	assert.True(t, truncated)

	require.NoError(t, os.WriteFile(path, []byte("a long build line\n"), 0o600))
	got, _, err = tailFile(path, 5)
	require.NoError(t, err)
	assert.Equal(t, "line\n", got)
}

func TestDetachedUpArgsPassesProfileAndExpiry(t *testing.T) {
	args, err := detachedUpArgs(&flags.GlobalFlags{}, createInput{
		Source: "image", MachineProfile: "large", ExpiresAfter: "8h", OnExpiry: "delete",
	})

	require.NoError(t, err)
	assert.Subset(t, args, []string{
		"--machine-profile=large", "--expires-after=8h", "--on-expiry=delete",
	})

	invalid := createInput{Source: "image", ExpiresAfter: "soon"}
	_, err = detachedUpArgs(&flags.GlobalFlags{}, invalid)
	assert.ErrorContains(t, err, "expires_after")
}
