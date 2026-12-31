//go:build !windows

package workspace

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const fakeDockerScript = `#!/bin/sh
echo "fake-out"
echo "fake-err" >&2
exit "${FAKE_EXIT:-0}"
`

const forwardDockerScript = `#!/bin/sh
set -eu
test "$1" = exec
shift
if [ "$1" = --env-file ]; then
    export LIFECYCLE_ENV_FILE="$2"
    shift 2
fi
shift
exec "$@"
`

func redirectStdio(t *testing.T) (stdout, stderr string) {
	t.Helper()
	dir := t.TempDir()
	outPath, errPath := filepath.Join(dir, "out"), filepath.Join(dir, "err")
	outFile, err := os.Create(outPath) //nolint:gosec // test file
	require.NoError(t, err)
	errFile, err := os.Create(errPath) //nolint:gosec // test file
	require.NoError(t, err)
	origOut, origErr := os.Stdout, os.Stderr
	os.Stdout, os.Stderr = outFile, errFile
	t.Cleanup(func() { os.Stdout, os.Stderr = origOut, origErr })

	return outPath, errPath
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path) //nolint:gosec // test file
	require.NoError(t, err)

	return string(data)
}

type recordedLifecycle struct {
	store *workspacelogs.Store
	runID string
	rec   *workspacelogs.Recorder
}

func newRecordedLifecycle(t *testing.T) *recordedLifecycle {
	t.Helper()
	store, err := workspacelogs.Open(workspacelogs.Options{Root: t.TempDir()})
	require.NoError(t, err)
	m, err := store.CreateRun(
		workspacelogs.RunSpec{Context: "default", Command: "run-user-commands"},
	)
	require.NoError(t, err)
	rec, err := workspacelogs.NewRecorder(workspacelogs.RecorderOptions{
		Backend: store, RunID: m.RunID, Location: workspacelogs.LocationContainer,
	})
	require.NoError(t, err)

	return &recordedLifecycle{store: store, runID: m.RunID, rec: rec}
}

func (r *recordedLifecycle) records(t *testing.T) []workspacelogs.Record {
	t.Helper()
	r.rec.Close(workspacelogs.ProducerTerminal, true)
	resp, err := r.store.Read(workspacelogs.ReadRequest{RunID: r.runID})
	require.NoError(t, err)

	return resp.Records
}

func outputOf(recs []workspacelogs.Record, stream workspacelogs.Stream, id string) string {
	var out string
	for i := range recs {
		r := &recs[i]
		if r.Kind == workspacelogs.KindOutput && r.Stream == stream && r.InvocationID == id {
			out += r.Text
		}
	}

	return out
}

func terminalInvocations(recs []workspacelogs.Record) map[string]*workspacelogs.Record {
	invocations := make(map[string]*workspacelogs.Record)
	for i := range recs {
		r := &recs[i]
		if r.Kind == workspacelogs.KindInvocation && r.State != workspacelogs.InvocationRunning {
			invocations[r.HookKey] = r
		}
	}
	return invocations
}

func lastInvocation(recs []workspacelogs.Record) *workspacelogs.Record {
	var last *workspacelogs.Record
	for i := range recs {
		if recs[i].Kind == workspacelogs.KindInvocation {
			last = &recs[i]
		}
	}

	return last
}

func execParams(t *testing.T, rec *workspacelogs.Recorder) *LifecycleExecParams {
	t.Helper()
	return execParamsWithScript(t, rec, fakeDockerScript)
}

func execParamsWithScript(
	t *testing.T, rec *workspacelogs.Recorder, script string,
) *LifecycleExecParams {
	t.Helper()
	path := filepath.Join(t.TempDir(), "docker")
	err := os.WriteFile(path, []byte(script), 0o700) //nolint:gosec // test script
	require.NoError(t, err)
	return &LifecycleExecParams{
		Ctx: t.Context(), Helper: &docker.DockerHelper{DockerCommand: path}, ContainerID: "c1",
		Recorder: rec, HookIndex: 2,
	}
}

func TestExecLifecycleHookRecordsOutputAndKeepsPassthrough(t *testing.T) {
	stdoutPath, stderrPath := redirectStdio(t)
	run := newRecordedLifecycle(t)

	err := ExecLifecycleHook(execParams(t, run.rec), "postCreateCommand",
		types.LifecycleHook{"setup": {"echo hi"}})
	require.NoError(t, err)

	assert.Equal(t, "fake-out\n", readFile(t, stdoutPath))
	assert.Equal(t, "fake-err\n", readFile(t, stderrPath))
	recs := run.records(t)
	inv := lastInvocation(recs)
	require.NotNil(t, inv)
	assert.Equal(t, "fake-out\n", outputOf(recs, workspacelogs.StreamStdout, inv.InvocationID))
	assert.Equal(t, "fake-err\n", outputOf(recs, workspacelogs.StreamStderr, inv.InvocationID))
	assert.Equal(t, workspacelogs.InvocationSucceeded, inv.State)
	assert.Equal(t, "postCreateCommand", inv.Hook)
	assert.Equal(t, "setup", inv.HookKey)
	require.NotNil(t, inv.HookIndex)
	assert.Equal(t, 2, *inv.HookIndex)
	require.NotNil(t, inv.ExitCode)
	assert.Zero(t, *inv.ExitCode)
}

func TestExecLifecycleHookRecordsFailureWithHint(t *testing.T) {
	redirectStdio(t)
	t.Setenv("FAKE_EXIT", "3")
	run := newRecordedLifecycle(t)

	err := ExecLifecycleHook(execParams(t, run.rec), "postStartCommand",
		types.LifecycleHook{"": {"false"}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "--source setup --run "+run.runID+" --hook postStartCommand")

	inv := lastInvocation(run.records(t))
	require.NotNil(t, inv)
	assert.Equal(t, workspacelogs.InvocationFailed, inv.State)
	require.NotNil(t, inv.ExitCode)
	assert.Equal(t, 3, *inv.ExitCode)
}

func TestExecLifecycleHookRecordsStartFailure(t *testing.T) {
	redirectStdio(t)
	run := newRecordedLifecycle(t)
	params := execParams(t, run.rec)
	params.Helper = &docker.DockerHelper{DockerCommand: filepath.Join(t.TempDir(), "missing")}

	require.Error(t, ExecLifecycleHook(params, "postCreateCommand",
		types.LifecycleHook{"": {"true"}}))

	inv := lastInvocation(run.records(t))
	require.NotNil(t, inv)
	assert.Equal(t, workspacelogs.InvocationFailed, inv.State)
	assert.Equal(t, "start_failed", inv.Reason)
	assert.Nil(t, inv.ExitCode)
}

func TestExecLifecycleHookKeepsNamedResults(t *testing.T) {
	redirectStdio(t)
	dir := t.TempDir()
	t.Setenv("LIFECYCLE_TEST_DIR", dir)
	run := newRecordedLifecycle(t)
	params := execParamsWithScript(t, run.rec, forwardDockerScript)
	params.EnvArgs = []string{"-e", "REPLAY_VALUE=present"}

	err := ExecLifecycleHook(params, "postCreateCommand", types.LifecycleHook{
		"first":  {"echo first-out; echo first-err >&2; exit 3"},
		"second": {"echo second-out; echo second-err >&2; exit 7"},
		"keep": {`printf '%s' "$LIFECYCLE_ENV_FILE" > "$LIFECYCLE_TEST_DIR/env-path"; ` +
			`cat "$LIFECYCLE_ENV_FILE"`},
		"empty": nil,
	})
	require.ErrorContains(t, err, `command "first" failed`)
	require.ErrorContains(t, err, `command "second" failed`)
	exit, ok := errors.AsType[*exec.ExitError](err)
	require.True(t, ok)
	require.Equal(t, 3, exit.ExitCode())
	assert.NoFileExists(t, readFile(t, filepath.Join(dir, "env-path")))
	assertNamedLifecycleResults(t, run.records(t))
}

func assertNamedLifecycleResults(t *testing.T, records []workspacelogs.Record) {
	t.Helper()
	invocations := terminalInvocations(records)
	require.Len(t, invocations, 3)
	for _, want := range []struct {
		key, stdout, stderr string
		state               workspacelogs.InvocationState
		code                int
	}{
		{"first", "first-out\n", "first-err\n", workspacelogs.InvocationFailed, 3},
		{"second", "second-out\n", "second-err\n", workspacelogs.InvocationFailed, 7},
		{"keep", "REPLAY_VALUE=present\n", "", workspacelogs.InvocationSucceeded, 0},
	} {
		inv := invocations[want.key]
		require.NotNil(t, inv, want.key)
		assert.Equal(t, want.state, inv.State, want.key)
		require.NotNil(t, inv.ExitCode, want.key)
		assert.Equal(t, want.code, *inv.ExitCode, want.key)
		stdout := outputOf(records, workspacelogs.StreamStdout, inv.InvocationID)
		stderr := outputOf(records, workspacelogs.StreamStderr, inv.InvocationID)
		assert.Equal(t, want.stdout, stdout, want.key)
		assert.Equal(t, want.stderr, stderr, want.key)
	}
}

func TestExecLifecycleHookRecordsNamedCancellation(t *testing.T) {
	redirectStdio(t)
	dir := t.TempDir()
	t.Setenv("LIFECYCLE_TEST_DIR", dir)
	run := newRecordedLifecycle(t)
	params := execParamsWithScript(t, run.rec, forwardDockerScript)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	params.Ctx = ctx
	done := make(chan error, 1)
	go func() {
		done <- ExecLifecycleHook(params, "postCreateCommand", types.LifecycleHook{
			"left":  {`: > "$LIFECYCLE_TEST_DIR/left"; exec sleep 5`},
			"right": {`: > "$LIFECYCLE_TEST_DIR/right"; exec sleep 5`},
		})
	}()
	assert.Eventually(t, func() bool {
		_, leftErr := os.Stat(filepath.Join(dir, "left"))
		_, rightErr := os.Stat(filepath.Join(dir, "right"))
		return leftErr == nil && rightErr == nil
	}, 3*time.Second, 10*time.Millisecond, "both siblings must start before cancellation")
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)

	invocations := terminalInvocations(run.records(t))
	for _, key := range []string{"left", "right"} {
		require.Contains(t, invocations, key)
		assert.Equal(t, workspacelogs.InvocationCanceled, invocations[key].State)
	}
}

func TestExecLifecycleHookWithoutRecorderIsUnchanged(t *testing.T) {
	stdoutPath, _ := redirectStdio(t)

	require.NoError(t, ExecLifecycleHook(execParams(t, nil), "postCreateCommand",
		types.LifecycleHook{"": {"x"}}))
	assert.Equal(t, "fake-out\n", readFile(t, stdoutPath))

	t.Setenv("FAKE_EXIT", "1")
	err := ExecLifecycleHook(execParams(t, nil), "postCreateCommand",
		types.LifecycleHook{"": {"x"}})
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "full output")
}

type lifecycleOutputSuite struct{ suite.Suite }

func TestLifecycleOutputSuite(t *testing.T) { suite.Run(t, new(lifecycleOutputSuite)) }

func (s *lifecycleOutputSuite) TestSuccessfulCommandWithLostOutput() {
	run := newRecordedLifecycle(s.T())
	rec := newLifecycleRecording(execParams(s.T(), run.rec), "postCreateCommand", sourceSetup)
	rec.finish(
		context.Background(),
		time.Second,
		&docker.LiveOutputError{Err: errors.New("bytes dropped")},
	)
	inv := lastInvocation(run.records(s.T()))
	s.Require().NotNil(inv)
	s.Equal(workspacelogs.InvocationFailed, inv.State)
	s.Equal("output_failed", inv.Reason)
	s.Require().NotNil(inv.ExitCode)
	s.Zero(*inv.ExitCode)
}

func (s *lifecycleOutputSuite) TestFileLiveOutputPreservesRawHookOutput() {
	stdoutPath, _ := redirectStdio(s.T())
	params := execParams(s.T(), nil)
	params.EnvArgs = []string{"-e", "API_TOKEN=fake-out"}
	s.Require().
		NoError(ExecLifecycleHook(params, "postCreateCommand", types.LifecycleHook{sourceSetup: {"echo hi"}}))
	s.Equal("fake-out\n", readFile(s.T(), stdoutPath))
}

func (s *lifecycleOutputSuite) TestFailedCommandWithLostOutput() {
	run := newRecordedLifecycle(s.T())
	rec := newLifecycleRecording(execParams(s.T(), run.rec), "postCreateCommand", sourceSetup)
	cmd := exec.Command("sh", "-c", "exit 7")
	exitErr := cmd.Run()
	s.Require().Error(exitErr)
	rec.finish(
		context.Background(),
		time.Second,
		errors.Join(exitErr, &docker.LiveOutputError{Err: errors.New("bytes dropped")}),
	)
	inv := lastInvocation(run.records(s.T()))
	s.Require().NotNil(inv)
	s.Equal(workspacelogs.InvocationFailed, inv.State)
	s.Equal("output_failed", inv.Reason)
	s.Require().NotNil(inv.ExitCode)
	s.Equal(7, *inv.ExitCode)
}
