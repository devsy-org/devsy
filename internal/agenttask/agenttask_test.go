//go:build !windows

package agenttask

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMain(m *testing.M) {
	if len(os.Args) > len(SuperviseArgs) && os.Args[1] == SuperviseArgs[0] {
		dir, _ := os.Getwd()
		store, err := ResolveStore(context.Background(), dir)
		if err == nil {
			err = Supervisor{
				Store: store,
				Log:   os.Stderr,
			}.Run(
				context.Background(),
				os.Args[len(os.Args)-1],
			)
		}
		if err != nil {
			_, _ = os.Stderr.WriteString(err.Error() + "\n")
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "git", args...) //nolint:gosec // G204: test arguments
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.invalid",
		"GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.invalid",
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_SYSTEM=/dev/null",
	)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	return strings.TrimSpace(string(out))
}

func newRepo(t *testing.T) Store {
	t.Helper()
	t.Setenv(RootVariable, "")
	t.Setenv("GIT_CONFIG_GLOBAL", "/dev/null")
	dir := t.TempDir()
	git(t, dir, "init", "-q", "-b", "main")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "kept.txt"), []byte("committed\n"), 0o600))
	git(t, dir, "add", "-A")
	git(t, dir, "commit", "-q", "-m", "first")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "draft.txt"), []byte("my draft\n"), 0o600))
	store, err := ResolveStore(t.Context(), dir)
	require.NoError(t, err)
	t.Cleanup(func() {
		states, _ := store.List()
		for _, state := range states {
			if state.Active() && state.SupervisorPID != 0 {
				_ = syscall.Kill(state.SupervisorPID, syscall.SIGKILL)
			}
		}
	})
	return store
}

func finished(t *testing.T, store Store, name string) *State {
	t.Helper()
	var state *State
	require.Eventually(t, func() bool {
		var err error
		state, err = store.Observe(name)
		return err == nil && !state.Active()
	}, 20*time.Second, 50*time.Millisecond)
	return state
}

func TestTaskFinishesWithoutItsStarter(t *testing.T) {
	store := newRepo(t)
	state, err := store.Start(t.Context(), Request{
		Name:    "fix",
		Task:    "write a file",
		Command: `sleep 1; printf '%s\n' "$DEVSY_TASK" > made.txt; echo "token is $SECRET"; echo finished`,
		Env:     []string{"SECRET=hunter2-value"},
	})
	require.NoError(t, err)
	assert.Equal(t, StatusRunning, state.Status)
	assert.NotZero(t, state.SupervisorPID)
	assert.NotEqual(t, os.Getpid(), state.SupervisorPID)

	state = finished(t, store, "fix")
	assert.Equal(t, StatusDone, state.Status)
	assert.Equal(t, "finished", state.LastOutput)
	assert.Equal(t, 1, state.Files)
	assert.Equal(t, 1, state.Added)

	log, err := os.ReadFile(store.OutputPath("fix"))
	require.NoError(t, err)
	assert.Contains(t, string(log), "token is ****")
	assert.NotContains(t, string(log), "hunter2")
	raw, err := os.ReadFile(filepath.Join(store.Root, "fix", stateFile))
	require.NoError(t, err)
	assert.NotContains(t, string(raw), "hunter2")
}

func TestQuestionAnswerAndFollowUp(t *testing.T) {
	store := newRepo(t)
	command := `if [ -z "$DEVSY_ANSWER" ]; then echo "which way?"; exit 7; fi
read -r line; echo "$line" > answer.txt; echo "went $DEVSY_ANSWER on turn $DEVSY_TURN"`
	_, err := store.Start(t.Context(), Request{Name: "ask", Command: command, WaitingExit: 7})
	require.NoError(t, err)
	state := finished(t, store, "ask")
	assert.Equal(t, StatusWaiting, state.Status)
	assert.Equal(t, "which way?", state.Question)

	_, err = store.Continue(t.Context(), Request{Name: "ask", Answer: "left"})
	require.NoError(t, err)
	state = finished(t, store, "ask")
	assert.Equal(t, StatusDone, state.Status)
	assert.Equal(t, "went left on turn 2", state.LastOutput)
	assert.Empty(t, state.Question)
	answer, err := os.ReadFile(filepath.Join(store.Dir, "answer.txt"))
	require.NoError(t, err)
	assert.Equal(t, "left\n", string(answer))
}

func TestAnswerWhileAnotherTaskRunsIsRefused(t *testing.T) {
	store := newRepo(t)
	_, err := store.Start(
		t.Context(),
		Request{Name: "ask", Command: "echo Which?; exit 7", WaitingExit: 7},
	)
	require.NoError(t, err)
	waiting := finished(t, store, "ask")
	require.Equal(t, StatusWaiting, waiting.Status)

	other, err := store.Start(t.Context(), Request{
		Name: "other", Command: `while [ ! -f finish ]; do sleep 0.1; done`,
	})
	require.NoError(t, err)
	defer func() {
		require.NoError(t, os.WriteFile(filepath.Join(store.Dir, "finish"), nil, 0o600))
		finished(t, store, "other")
	}()
	require.Equal(t, StatusRunning, other.Status)
	_, err = store.Continue(t.Context(), Request{
		Name: waiting.Name, QuestionID: waiting.QuestionID, Answer: choiceLeft,
	})
	require.ErrorContains(t, err, "task other is still working")
	state, err := store.Observe(waiting.Name)
	require.NoError(t, err)
	assert.Equal(t, waiting.QuestionID, state.QuestionID)
	assert.Equal(t, StatusWaiting, state.Status)
}

func TestOutcomes(t *testing.T) {
	store := newRepo(t)
	cases := []struct {
		name    string
		request Request
		status  Status
	}{
		{"failed", Request{Command: "exit 3"}, StatusFailed},
		{"login-exit", Request{Command: "exit 41", LoginExit: 41}, StatusNoLogin},
		{
			"login-text",
			Request{Command: "echo Not logged in; exit 1", LoginText: []string{"Not logged in"}},
			StatusNoLogin,
		},
		{"timeout", Request{Command: "sleep 30", TimeoutSeconds: 1}, StatusFailed},
	}
	for _, c := range cases {
		c.request.Name = c.name
		_, err := store.Start(t.Context(), c.request)
		require.NoError(t, err)
		assert.Equal(t, c.status, finished(t, store, c.name).Status, c.name)
	}
}

func TestStopEndsTheWholeProcessGroup(t *testing.T) {
	store := newRepo(t)
	_, err := store.Start(t.Context(), Request{
		Name: "long", Command: `echo started; sh -c 'sleep 300' & wait`,
	})
	require.NoError(t, err)
	_, err = store.Start(t.Context(), Request{Name: "second", Command: "true"})
	require.ErrorContains(t, err, "still working")

	poll, err := store.Poll(t.Context(), "", 0, 10*time.Second)
	require.NoError(t, err)
	assert.Equal(t, "started\n", string(poll.Data))

	state, err := store.Stop(t.Context(), "long")
	require.NoError(t, err)
	assert.Equal(t, StatusStopped, state.Status)
	out, _ := exec.CommandContext(t.Context(), "pgrep", "-f", "sleep 300").Output()
	assert.Empty(t, strings.TrimSpace(string(out)))
}

func TestKilledSupervisorReadsAsInterruptedAndCanContinue(t *testing.T) {
	store := newRepo(t)
	state, err := store.Start(t.Context(), Request{
		Name:    "crash",
		Command: `if [ "$DEVSY_TURN" = 1 ]; then echo half > half.txt; sleep 301; fi; echo resumed`,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(store.Dir, "half.txt"))
		return err == nil
	}, 10*time.Second, 50*time.Millisecond)
	require.NoError(t, syscall.Kill(-state.SupervisorPID, syscall.SIGKILL))
	t.Cleanup(
		func() { _ = exec.CommandContext(context.Background(), "pkill", "-f", "sleep 301").Run() },
	)

	require.Eventually(t, func() bool {
		state, err = store.Observe("crash")
		return err == nil && state.Status == StatusInterrupted
	}, 10*time.Second, 50*time.Millisecond)
	assert.Contains(t, state.Error, "stopped or restarted")

	_, err = store.Continue(t.Context(), Request{Name: "crash"})
	require.NoError(t, err)
	state = finished(t, store, "crash")
	assert.Equal(t, StatusDone, state.Status)
	assert.Equal(t, 1, state.Files)
}

func TestDiscardReturnsTheFolderAndKeepsTheResult(t *testing.T) {
	store := newRepo(t)
	_, err := store.Start(t.Context(), Request{
		Name: "undo",
		Command: `echo changed > kept.txt; echo new > new.txt; rm draft.txt
git -c user.name=a -c user.email=a@example.invalid commit -qam "agent commit"`,
	})
	require.NoError(t, err)
	state := finished(t, store, "undo")
	require.Equal(t, StatusDone, state.Status)
	assert.Equal(t, 3, state.Files)
	head := state.BaseHead

	var diff strings.Builder
	require.NoError(t, store.Diff(t.Context(), "undo", &diff))
	assert.Contains(t, diff.String(), "+changed")

	state, err = store.Discard(t.Context(), "undo")
	require.NoError(t, err)
	assert.True(t, state.Discarded)
	assert.Equal(t, head, git(t, store.Dir, "rev-parse", "HEAD"))
	kept, _ := os.ReadFile(filepath.Join(store.Dir, "kept.txt"))
	assert.Equal(t, "committed\n", string(kept))
	draft, _ := os.ReadFile(filepath.Join(store.Dir, "draft.txt"))
	assert.Equal(t, "my draft\n", string(draft))
	assert.NoFileExists(t, filepath.Join(store.Dir, "new.txt"))
	assert.Equal(t, "?? draft.txt", git(t, store.Dir, "status", "--porcelain"))
	assert.Equal(t, "new", git(t, store.Dir, "show", DiscardedRef("undo")+":new.txt"))
}

func TestKeepRecordsTheResultAndCanMakeABranch(t *testing.T) {
	store := newRepo(t)
	_, err := store.Start(t.Context(), Request{Name: "keep", Command: "echo kept > result.txt"})
	require.NoError(t, err)
	require.Equal(t, StatusDone, finished(t, store, "keep").Status)
	head := git(t, store.Dir, "rev-parse", "HEAD")

	state, err := store.Keep(t.Context(), "", KeepOptions{Branch: "agent/keep"})
	require.NoError(t, err)
	assert.True(t, state.Kept)
	assert.Equal(t, "agent/keep", state.KeptBranch)
	assert.Equal(t, "kept", git(t, store.Dir, "show", "agent/keep:result.txt"))
	assert.Equal(t, "kept", git(t, store.Dir, "show", KeptRef("keep")+":result.txt"))
	assert.Equal(t, head, git(t, store.Dir, "rev-parse", "agent/keep^"))
	assert.Equal(t, head, git(t, store.Dir, "rev-parse", "HEAD"))
	assert.FileExists(t, filepath.Join(store.Dir, "result.txt"))

	git(t, store.Dir, "branch", "taken", head)
	_, err = store.Keep(t.Context(), "keep", KeepOptions{Branch: "taken"})
	require.ErrorContains(t, err, "already exists")
	assert.Equal(t, head, git(t, store.Dir, "rev-parse", "taken"))
	_, err = store.Discard(t.Context(), "keep")
	require.NoError(t, err)
	_, err = store.Keep(t.Context(), "keep", KeepOptions{})
	require.ErrorContains(t, err, "was discarded")
}

func TestMachineSeesAWorkingTaskUntilTheCeiling(t *testing.T) {
	store := newRepo(t)
	_, err := store.Start(t.Context(), Request{Name: "busy", Command: "sleep 3"})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return !WorkingSince(store.Dir, time.Now()).IsZero()
	}, 5*time.Second, 50*time.Millisecond)

	later := time.Now().Add(MaxIdleHold + time.Minute)
	assert.True(t, WorkingSince(store.Dir, later).IsZero())
	assert.True(t, WorkingSince(store.Dir, time.Now().Add(2*heartbeatFresh)).IsZero())

	require.Equal(t, StatusDone, finished(t, store, "busy").Status)
	assert.True(t, WorkingSince(store.Dir, time.Now()).IsZero())
	assert.True(t, WorkingSince("", time.Now()).IsZero())
	assert.True(t, WorkingSince(t.TempDir(), time.Now()).IsZero())
}

func TestKeptResultTravelsAsABundleAndKeepCanBeRepeated(t *testing.T) {
	store := newRepo(t)
	_, err := store.Start(t.Context(), Request{Name: "send", Command: "echo sent > sent.txt"})
	require.NoError(t, err)
	finished(t, store, "send")
	require.Error(t, store.Bundle(t.Context(), "send", nil, io.Discard))

	state, err := store.Keep(t.Context(), "send", KeepOptions{Branch: "agent/send"})
	require.NoError(t, err)
	again, err := store.Keep(t.Context(), "send", KeepOptions{Branch: "agent/send"})
	require.NoError(t, err)
	assert.Equal(t, state.KeptCommit, again.KeptCommit)

	other := t.TempDir()
	git(t, other, "clone", "-q", store.Dir, ".")
	bundle := filepath.Join(t.TempDir(), "result.bundle")
	file, err := os.Create(bundle) //nolint:gosec // G304: a file in the test's own folder
	require.NoError(t, err)
	require.NoError(t, store.Bundle(t.Context(), "send", []string{state.BaseHead, "junk"}, file))
	require.NoError(t, file.Close())
	git(t, other, "bundle", "unbundle", bundle)
	assert.Equal(t, "sent", git(t, other, "show", state.KeptCommit+":sent.txt"))
	info, err := os.Stat(bundle)
	require.NoError(t, err)
	assert.Less(t, info.Size(), int64(2000))
}
