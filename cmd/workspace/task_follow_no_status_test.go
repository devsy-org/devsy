package workspace

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/flags/names"
	"github.com/devsy-org/devsy/pkg/status"
	"github.com/devsy-org/devsy/pkg/task"
	"github.com/spf13/cobra"
	"github.com/stretchr/testify/require"
)

const (
	followDiagnostic = "worker raw diagnostic"
	followFormatText = "text"
)

// followCommandPathManager backs both task.NewStore and the worker streams
// file, which the command resolves through the default path manager.
type followCommandPathManager struct {
	config.PathManager
	runtimeDir string
	taskDir    string
}

func (f followCommandPathManager) RuntimeDir() (string, error) { return f.runtimeDir, nil }

func (f followCommandPathManager) ProcessStreamsFile(name string) (string, error) {
	return filepath.Join(f.runtimeDir, name+".streams"), nil
}

func (f followCommandPathManager) TaskDir() (string, error) { return f.taskDir, nil }

type taskCommandRun struct {
	stdout string
	stderr string
	err    error
}

type followTaskOutcome int

const (
	followRunning followTaskOutcome = iota
	followSucceeded
	followFailed
)

// seedFollowTask records a task phase and a worker stream that mixes a
// replayed status envelope, a raw diagnostic and a result envelope.
func seedFollowTask(t *testing.T, outcome followTaskOutcome) string {
	t.Helper()
	t.Setenv(config.EnvNoStatus, "")
	t.Setenv(config.EnvUI, "")
	config.SetPathManager(followCommandPathManager{runtimeDir: t.TempDir(), taskDir: t.TempDir()})
	t.Cleanup(config.ResetPathManager)
	store, err := task.NewStore()
	require.NoError(t, err)
	tk, err := store.Create(task.CreateOptions{Command: "up"})
	require.NoError(t, err)
	tk.Reporter().Report(status.Event{
		Phase: status.PhaseStartingContainer, OperationID: "op", State: status.StateStarted,
	})

	var worker bytes.Buffer
	require.NoError(t, devcconfig.WriteStatusJSON(&worker, status.Event{
		Phase: status.PhaseLaunchingIDE, OperationID: "ide", State: status.StateStarted,
	}))
	worker.WriteString(followDiagnostic + "\n")
	worker.WriteString(`{"kind":"result","outcome":"success"}` + "\n")
	path, err := config.DefaultPathManager().ProcessStreamsFile(task.WorkerProcessName(tk.ID()))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, worker.Bytes(), 0o600))

	switch outcome {
	case followSucceeded:
		require.NoError(t, tk.Succeed(nil))
	case followFailed:
		require.NoError(t, tk.Fail(errors.New("worker exploded")))
	case followRunning:
	}
	return tk.ID()
}

// runTaskCommand builds the global flags after the test's env is set, so
// DEVSY_NO_STATUS binds the same way it does for the real root command.
func runTaskCommand(t *testing.T, args ...string) taskCommandRun {
	t.Helper()
	root := &cobra.Command{Use: "devsy", SilenceErrors: true, SilenceUsage: true}
	root.AddCommand(NewTaskCmd(flags.SetGlobalFlags(root.PersistentFlags())))
	root.SetArgs(append([]string{"task"}, args...))

	readStdout := redirectStdFile(t, &os.Stdout)
	readStderr := redirectStdFile(t, &os.Stderr)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := root.ExecuteContext(ctx)
	return taskCommandRun{stdout: readStdout(), stderr: readStderr(), err: err}
}

func redirectStdFile(t *testing.T, target **os.File) func() string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "std")
	file, err := os.Create(path) // #nosec G304 -- path is t.TempDir()-derived
	require.NoError(t, err)
	original := *target
	*target = file
	restore := func() {
		*target = original
		_ = file.Close()
	}
	t.Cleanup(restore)
	return func() string {
		restore()
		data, err := os.ReadFile(path) // #nosec G304 -- path is t.TempDir()-derived
		require.NoError(t, err)
		return string(data)
	}
}

func followArgs(id, format string, extra ...string) []string {
	args := []string{
		"logs", id, "--" + names.Follow, "--" + names.Interval, "1ms",
		"--" + names.ResultFormat, format,
	}
	return append(args, extra...)
}

func noStatusFlag() string { return "--" + names.NoStatus }

func outputLines(output string) []string {
	return strings.Split(strings.TrimSpace(output), "\n")
}

func requireStatusLines(t *testing.T, output string, want int) {
	t.Helper()
	got := 0
	for _, line := range outputLines(output) {
		if _, ok := devcconfig.ParseStatusLine(line); ok {
			got++
		}
	}
	require.Equal(t, want, got, "status lines in %q", output)
}

type suppressionCase struct {
	name  string
	env   string
	extra []string
}

func suppressionCases() []suppressionCase {
	return []suppressionCase{
		{name: "flag", extra: []string{noStatusFlag()}},
		{name: "env", env: "true"},
	}
}

func TestFollowTaskTextNoStatus(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		id := seedFollowTask(t, followSucceeded)
		run := runTaskCommand(t, followArgs(id, followFormatText)...)
		require.NoError(t, run.err)
		require.Equal(t,
			"task "+id+": "+string(status.PhaseStartingContainer)+"\ntask "+id+": succeeded\n",
			run.stdout)
		require.Equal(t, followDiagnostic+"\n", run.stderr)
	})
	for _, tc := range suppressionCases() {
		t.Run(tc.name, func(t *testing.T) {
			id := seedFollowTask(t, followSucceeded)
			t.Setenv(config.EnvNoStatus, tc.env)
			run := runTaskCommand(t, followArgs(id, followFormatText, tc.extra...)...)
			require.NoError(t, run.err)
			require.Equal(t, "task "+id+": succeeded\n", run.stdout)
			require.Equal(t, followDiagnostic+"\n", run.stderr)
		})
	}
}

func TestFollowTaskJSONNoStatus(t *testing.T) {
	t.Run("default", func(t *testing.T) {
		id := seedFollowTask(t, followSucceeded)
		run := runTaskCommand(t, followArgs(id, formatJSON)...)
		require.NoError(t, run.err)
		// One replayed worker status plus one synthesized transition.
		requireStatusLines(t, run.stdout, 2)
		lines := outputLines(run.stdout)
		require.Len(t, lines, 3)
		require.Contains(t, lines[2], `"kind":"result"`)
		require.Equal(t, followDiagnostic+"\n", run.stderr)
	})
	for _, tc := range suppressionCases() {
		t.Run(tc.name, func(t *testing.T) {
			id := seedFollowTask(t, followSucceeded)
			t.Setenv(config.EnvNoStatus, tc.env)
			run := runTaskCommand(t, followArgs(id, formatJSON, tc.extra...)...)
			require.NoError(t, run.err)
			lines := outputLines(run.stdout)
			require.Len(t, lines, 1, "stdout %q", run.stdout)
			require.Contains(t, lines[0], `"kind":"result"`)
			// Dropped envelopes must not be rerouted to stderr.
			require.Equal(t, followDiagnostic+"\n", run.stderr)
		})
	}
}

func TestFollowTaskFailureUnchangedByNoStatus(t *testing.T) {
	for _, format := range []string{followFormatText, formatJSON} {
		t.Run(format, func(t *testing.T) {
			id := seedFollowTask(t, followFailed)
			baseline := runTaskCommand(t, followArgs(id, format)...)
			suppressed := runTaskCommand(t, followArgs(id, format, noStatusFlag())...)

			require.Error(t, baseline.err)
			require.Equal(t, baseline.err, suppressed.err)
			require.Equal(t, followDiagnostic+"\n", baseline.stderr)
			require.Equal(t, baseline.stderr, suppressed.stderr)
			requireStatusLines(t, suppressed.stdout, 0)
			require.NotContains(t, suppressed.stdout, string(status.PhaseStartingContainer))
		})
	}
}

func TestTaskSnapshotIgnoresNoStatus(t *testing.T) {
	id := seedFollowTask(t, followRunning)
	for _, args := range [][]string{
		{"logs", id},
		{"get", id},
	} {
		t.Run(args[0], func(t *testing.T) {
			run := runTaskCommand(t,
				append(args, "--"+names.ResultFormat, formatJSON, noStatusFlag())...)
			require.NoError(t, run.err)
			event, ok := devcconfig.ParseStatusLine(strings.TrimSpace(run.stdout))
			require.True(t, ok, "snapshot %q", run.stdout)
			require.Equal(t, status.PhaseStartingContainer, event.Phase)
		})
	}
}

func TestFollowTaskDesktopKeepsTimeline(t *testing.T) {
	for _, tc := range suppressionCases() {
		t.Run(tc.name, func(t *testing.T) {
			id := seedFollowTask(t, followSucceeded)
			t.Setenv(config.EnvNoStatus, tc.env)
			t.Setenv(config.EnvUI, "true")
			run := runTaskCommand(t, followArgs(id, formatJSON, tc.extra...)...)
			require.NoError(t, run.err)
			requireStatusLines(t, run.stdout, 2)
			require.Equal(t, followDiagnostic+"\n", run.stderr)
		})
	}
}
