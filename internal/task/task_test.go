package task

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/gofrs/flock"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := NewStoreAt(t.TempDir())
	if err != nil {
		t.Fatalf("NewStoreAt: %v", err)
	}
	return store
}

func TestGetRejectsPathTraversal(t *testing.T) {
	store := newTestStore(t)
	for _, id := range []string{"../escape", "a/../../b", "/etc/passwd", ".", ".."} {
		if _, err := store.Get(id); err == nil {
			t.Errorf("Get(%q) = nil error, want rejection", id)
		}
	}
}

func TestDeleteRejectsPathTraversal(t *testing.T) {
	store := newTestStore(t)
	if err := store.Delete("../escape", true); err == nil {
		t.Error("Delete with traversal id = nil error, want rejection")
	}
}

func TestCreateStartsPending(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status != StatusPending {
		t.Errorf("status = %q, want %q", state.Status, StatusPending)
	}
}

func TestReporterTransitionsToRunning(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	reporter := task.Reporter()
	status.Enter(reporter, status.PhaseBuildingImage, "")

	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status != StatusRunning {
		t.Errorf("status = %q, want %q", state.Status, StatusRunning)
	}
	if state.Phase != string(status.PhaseBuildingImage) {
		t.Errorf("phase = %q, want %q", state.Phase, status.PhaseBuildingImage)
	}
}

func TestReporterRecordsFailure(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	status.Fail(task.Reporter(), status.PhaseRunningLifecycleHook, errors.New("boom"))

	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Error != "boom" {
		t.Errorf("error = %q, want %q", state.Error, "boom")
	}
	if state.Status != StatusFailed {
		t.Errorf("status = %q, want %q", state.Status, StatusFailed)
	}
	if !state.Status.Terminal() {
		t.Error("a failed-phase report must leave the task in a terminal state")
	}
}

func TestReporterRecordsFailureStateAndSanitizedMessage(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	task.Reporter().Report(status.Event{
		Phase: status.PhaseBuildingImage,
		State: status.StateFailed,
		Step:  "image",
		Error: &status.ErrorInfo{
			Code:    "build_failed",
			Message: "development image could not be built",
		},
	})

	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status != StatusFailed || state.Phase != string(status.PhaseBuildingImage) {
		t.Fatalf("unexpected task state: %+v", state)
	}
	if state.Error != "development image could not be built" {
		t.Fatalf("task retained raw error: %q", state.Error)
	}
}

func TestReporterKeepsRecoverableSSHFailureNonTerminal(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	task.Reporter().Report(status.Event{
		Phase: status.PhaseStartingSSHTunnel,
		State: status.StateFailed,
		Error: &status.ErrorInfo{Message: "tunnel unavailable"},
	})

	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get after recoverable failure: %v", err)
	}
	if state.Status != StatusRunning {
		t.Fatalf("status = %q, want %q", state.Status, StatusRunning)
	}
	if state.Error != "tunnel unavailable" {
		t.Fatalf("error = %q, want recoverable failure metadata", state.Error)
	}

	if err := task.Succeed(nil); err != nil {
		t.Fatalf("Succeed: %v", err)
	}
	state, err = store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get after success: %v", err)
	}
	if state.Status != StatusSucceeded {
		t.Fatalf("status after fallback success = %q, want %q", state.Status, StatusSucceeded)
	}
}

func TestReporterPersistsCurrentStatusMetadata(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	task.Reporter().Report(status.Event{
		Phase:             status.PhaseBuildingImage,
		Step:              "image",
		State:             status.StateFailed,
		OperationID:       "op-17",
		ParentOperationID: "op-9",
		Duration:          1500 * time.Millisecond,
		Error: &status.ErrorInfo{
			Code:    "docker_daemon_unreachable",
			Message: "Docker daemon is unavailable.",
			Hint:    "Start Docker and retry.",
			Context: map[string]string{"context": "desktop-linux"},
		},
	})

	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	assertCurrentStatusMetadata(t, state)
}

func TestReporterRedactsPersistedFailureMetadata(t *testing.T) {
	t.Setenv("DEVSY_TASK_SECRET", "task-secret-846297")
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	tk.Reporter().Report(status.Event{
		Phase:             status.PhaseBuildingImage,
		Step:              "build task-secret-846297",
		State:             status.StateFailed,
		OperationID:       "op-task-secret-846297",
		ParentOperationID: "parent-task-secret-846297",
		Error: &status.ErrorInfo{
			Code:    "task-secret-846297",
			Message: "failed with task-secret-846297",
			Hint:    "retry task-secret-846297",
			Context: map[string]string{"token": "task-secret-846297"},
		},
	})

	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	values := []string{
		state.Error, state.ErrorCode, state.ErrorHint, state.ErrorContext["token"],
		state.Step, state.OperationID, state.ParentOperationID,
	}
	for _, value := range values {
		if strings.Contains(value, "task-secret-846297") {
			t.Fatalf("task state leaked secret: %+v", state)
		}
	}
}

func assertCurrentStatusMetadata(t *testing.T, state *State) {
	t.Helper()
	if state.OperationID != "op-17" || state.ParentOperationID != "op-9" ||
		state.DurationMs != 1500 {
		t.Fatalf("status metadata was not persisted: %+v", state)
	}
	if state.ErrorCode != "docker_daemon_unreachable" ||
		state.ErrorHint != "Start Docker and retry." ||
		state.ErrorContext["context"] != "desktop-linux" {
		t.Fatalf("structured error metadata was not persisted: %+v", state)
	}
}

func TestSucceedRecordsResult(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	result := &config.Result{RecoveryContainer: true}
	if err := task.Succeed(result); err != nil {
		t.Fatalf("Succeed: %v", err)
	}

	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status != StatusSucceeded {
		t.Errorf("status = %q, want %q", state.Status, StatusSucceeded)
	}
	if state.Result == nil || !state.Result.RecoveryContainer {
		t.Errorf("result = %+v, want RecoveryContainer=true", state.Result)
	}
	if !state.Status.Terminal() {
		t.Error("expected Succeeded to be terminal")
	}
}

func TestFailRecordsError(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := task.Fail(errors.New("container build failed")); err != nil {
		t.Fatalf("Fail: %v", err)
	}

	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status != StatusFailed {
		t.Errorf("status = %q, want %q", state.Status, StatusFailed)
	}
	if state.Error != "container build failed" {
		t.Errorf("error = %q", state.Error)
	}
}

func TestListOrdersMostRecentFirst(t *testing.T) {
	store := newTestStore(t)
	first, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	// Force distinct StartedAt values without relying on real wall-clock gaps.
	if err := store.update(first.ID(), func(s *State) {
		s.StartedAt = s.StartedAt.Add(-time.Hour)
	}); err != nil {
		t.Fatalf("backdate first: %v", err)
	}
	second, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	states, err := store.List()
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(states) != 2 {
		t.Fatalf("expected 2 tasks, got %d", len(states))
	}
	if states[0].ID != second.ID() || states[1].ID != first.ID() {
		t.Errorf("unexpected order: %+v", states)
	}
}

func TestSetPIDPersists(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := task.SetPID(os.Getpid()); err != nil {
		t.Fatalf("SetPID: %v", err)
	}

	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.PID != os.Getpid() {
		t.Errorf("PID = %d, want %d", state.PID, os.Getpid())
	}
	if state.Process == nil || state.Process.PID != os.Getpid() ||
		state.Process.TreeKind != command.ProcessTreeLegacyPID {
		t.Errorf("process reference = %+v, want legacy PID reference", state.Process)
	}
}

func TestCancelIntentWaitsForProcessPublicationAndCleanup(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := tk.BeginLaunch(); err != nil {
		t.Fatalf("BeginLaunch: %v", err)
	}

	cleaned := make(chan command.ProcessRef, 1)
	store.processController = fakeProcessController{
		cleanup: func(ref command.ProcessRef) error {
			cleaned <- ref
			return nil
		},
	}
	cancelDone := make(chan error, 1)
	go func() { cancelDone <- tk.Cancel() }()
	waitForCancelRequest(t, store, tk.ID())

	assertCancelIntent(t, store, tk.ID())
	if err := tk.Succeed(&config.Result{}); err != nil {
		t.Fatalf("Succeed during cancellation: %v", err)
	}
	if err := tk.SetProcess(command.ProcessRef{
		PID:      4242,
		TreeKind: command.ProcessTreeUnixGroup,
		TreeID:   "4242",
	}); err != nil {
		t.Fatalf("SetProcess: %v", err)
	}

	assertProcessCleaned(t, cleaned, cancelDone)
	assertTaskCanceledResult(t, store, tk.ID())
}

func assertCancelIntent(t *testing.T, store *Store, id string) {
	state, err := store.Get(id)
	if err != nil {
		t.Fatalf("Get pending cancellation: %v", err)
	}
	if state.Status.Terminal() || !state.CancelRequested {
		t.Fatalf("cancel intent state = %+v, want non-terminal requested state", state)
	}
}

func assertProcessCleaned(t *testing.T, cleaned chan command.ProcessRef, cancelDone chan error) {
	select {
	case ref := <-cleaned:
		if ref.PID != 4242 || ref.TreeID != "4242" {
			t.Fatalf("cleaned process = %+v", ref)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation finalized without process-tree cleanup")
	}
	if err := <-cancelDone; err != nil {
		t.Fatalf("Cancel: %v", err)
	}
}

func assertTaskCanceledResult(t *testing.T, store *Store, id string) {
	state, err := store.Get(id)
	if err != nil {
		t.Fatalf("Get canceled task: %v", err)
	}
	if !state.Canceled() || state.Result != nil {
		t.Fatalf("final cancellation state = %+v", state)
	}
}

func TestCancelFinalizesLaunchAbandonedByLauncher(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := tk.BeginLaunch(); err != nil {
		t.Fatalf("BeginLaunch: %v", err)
	}
	if err := releaseLauncherLock(tk); err != nil {
		t.Fatalf("release abandoned launcher lock: %v", err)
	}

	if err := tk.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !state.Canceled() || state.LaunchPending {
		t.Fatalf("abandoned launch state = %+v", state)
	}
}

func TestCancelWithoutPIDMarksFailed(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := task.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status != StatusFailed {
		t.Errorf("status = %q, want %q", state.Status, StatusFailed)
	}
	if state.Error != ErrCanceled.Error() {
		t.Errorf("error = %q, want %q", state.Error, ErrCanceled.Error())
	}
	if state.ErrorCode != string(clierr.CodeCanceled) || state.ErrorHint == "" {
		t.Errorf(
			"cancellation metadata = (%q, %q), want stable code and hint",
			state.ErrorCode,
			state.ErrorHint,
		)
	}
}

func TestCancelHoldsWorkerLockThroughCancellationCommit(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	lockClaimed := make(chan struct{})
	continueCancel := make(chan struct{})
	store.afterCancelLockClaimedHook = func() {
		close(lockClaimed)
		<-continueCancel
	}
	cancelDone := make(chan error, 1)
	go func() { cancelDone <- tk.Cancel() }()
	<-lockClaimed

	path, err := store.workerLockPath(tk.ID())
	if err != nil {
		t.Fatalf("workerLockPath: %v", err)
	}
	workerLock := flock.New(path)
	assertWorkerLock(t, workerLock, false, "while Cancel owns worker lock")

	close(continueCancel)
	if err := <-cancelDone; err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	assertWorkerLock(t, workerLock, true, "after Cancel")
	defer func() { _ = workerLock.Unlock() }()

	requireCanceledState(t, store, tk.ID())
}

func assertWorkerLock(t *testing.T, lock *flock.Flock, wantLocked bool, when string) {
	t.Helper()
	locked, err := lock.TryLock()
	if err != nil {
		t.Fatalf("TryLock %s: %v", when, err)
	}
	if locked != wantLocked {
		if locked {
			_ = lock.Unlock()
		}
		t.Fatalf("worker lock held %t %s, want %t", locked, when, wantLocked)
	}
}

// stateWaitTimeout only bounds a wait that never succeeds. It is far above
// scheduler noise on loaded CI runners.
const stateWaitTimeout = 30 * time.Second

var errStateWaitTimeout = errors.New("timed out waiting for task state")

func pollState(store *Store, id string, timeout time.Duration, done func(*State) bool) error {
	deadline := time.NewTimer(timeout)
	ticker := time.NewTicker(time.Millisecond)
	defer deadline.Stop()
	defer ticker.Stop()
	for {
		state, err := store.Get(id)
		if err != nil {
			return fmt.Errorf("get task state: %w", err)
		}
		if done(state) {
			return nil
		}
		select {
		case <-deadline.C:
			return errStateWaitTimeout
		case <-ticker.C:
		}
	}
}

func requireStateWait(t *testing.T, err error, timeoutMsg string) {
	t.Helper()
	if errors.Is(err, errStateWaitTimeout) {
		t.Fatal(timeoutMsg)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func waitForCancelRequest(t *testing.T, store *Store, id string) {
	t.Helper()
	err := pollState(store, id, stateWaitTimeout, func(state *State) bool {
		return state.CancelRequested
	})
	requireStateWait(t, err, "cancellation request was not persisted")
}

func TestPollStateReturnsWhenConditionHolds(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	calls := 0
	err = pollState(store, tk.ID(), stateWaitTimeout, func(*State) bool {
		calls++
		return calls == 3
	})
	if err != nil {
		t.Fatalf("pollState: %v", err)
	}
	if calls != 3 {
		t.Errorf("condition checked %d times, want 3", calls)
	}
}

func TestPollStateTimesOutWhenConditionNeverHolds(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	err = pollState(store, tk.ID(), 20*time.Millisecond, func(state *State) bool {
		return state.CancelRequested
	})
	if !errors.Is(err, errStateWaitTimeout) {
		t.Fatalf("pollState = %v, want errStateWaitTimeout", err)
	}
}

func TestPollStateReportsStoreError(t *testing.T) {
	store := newTestStore(t)
	err := pollState(store, "missing", stateWaitTimeout, func(*State) bool { return false })
	if err == nil || errors.Is(err, errStateWaitTimeout) {
		t.Fatalf("pollState = %v, want a store error", err)
	}
}

func TestOverlappingCancelsBeforePIDBothSucceed(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	lockClaimed := make(chan struct{})
	continueCancel := make(chan struct{})
	store.afterCancelLockClaimedHook = func() {
		close(lockClaimed)
		<-continueCancel
	}
	firstDone := make(chan error, 1)
	go func() { firstDone <- tk.Cancel() }()
	<-lockClaimed
	firstState, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get first cancellation state: %v", err)
	}

	secondDone := make(chan error, 1)
	secondStarted := make(chan struct{})
	go func() {
		close(secondStarted)
		secondDone <- tk.Cancel()
	}()
	<-secondStarted
	waitForStateUpdate(t, store, tk.ID(), firstState)
	close(continueCancel)

	if err := <-firstDone; err != nil {
		t.Fatalf("first Cancel: %v", err)
	}
	if err := <-secondDone; err != nil {
		t.Fatalf("second Cancel: %v", err)
	}
	requireCanceledState(t, store, tk.ID())
}

func waitForStateUpdate(t *testing.T, store *Store, tkID string, firstState *State) {
	t.Helper()
	err := pollState(store, tkID, stateWaitTimeout, func(state *State) bool {
		return state.UpdatedAt.After(firstState.UpdatedAt)
	})
	requireStateWait(t, err, "second cancellation did not publish its request")
}

func TestCancelOnTerminalTaskIsNoop(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := task.Succeed(&config.Result{}); err != nil {
		t.Fatalf("Succeed: %v", err)
	}

	if err := task.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status != StatusSucceeded {
		t.Errorf("status = %q, want unchanged %q", state.Status, StatusSucceeded)
	}
}

// A canceled task's outcome must survive its worker finishing afterwards:
// the worker doesn't observe the cancel and reports its own result on the way
// out, which would otherwise erase the reason the task actually stopped.
func TestTerminalStateSurvivesLateWorkerReports(t *testing.T) {
	for _, tc := range []struct {
		name string
		late func(*Task) error
	}{
		{"succeed", func(tk *Task) error { return tk.Succeed(&config.Result{}) }},
		{"fail", func(tk *Task) error { return tk.Fail(errors.New("worker exited")) }},
		{"report", func(tk *Task) error {
			tk.Reporter().Report(status.Event{Phase: status.PhaseReady, State: status.StateStarted})
			return nil
		}},
	} {
		t.Run(tc.name, func(t *testing.T) { requireCancelOutcomeSurvives(t, tc.late) })
	}
}

func requireCancelOutcomeSurvives(t *testing.T, late func(*Task) error) {
	t.Helper()
	store := newTestStore(t)
	tsk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := tsk.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	if err := late(tsk); err != nil {
		t.Fatalf("late report: %v", err)
	}

	state, err := store.Get(tsk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status != StatusFailed {
		t.Errorf("status = %q, want %q", state.Status, StatusFailed)
	}
	if state.Error != ErrCanceled.Error() {
		t.Errorf("error = %q, want %q", state.Error, ErrCanceled.Error())
	}
}

func TestCreateStoresLabels(t *testing.T) {
	store := newTestStore(t)
	tsk, err := store.Create(CreateOptions{Command: "up", WorkspaceID: "my-ws"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	state, err := store.Get(tsk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Command != "up" || state.WorkspaceID != "my-ws" {
		t.Errorf("unexpected labels: %+v", state)
	}
}

func TestDeleteRequiresTerminalUnlessForced(t *testing.T) {
	store := newTestStore(t)
	tsk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	if err := store.Delete(tsk.ID(), false); err == nil {
		t.Error("expected Delete to fail on a non-terminal task")
	}
	if err := store.Delete(tsk.ID(), true); err != nil {
		t.Fatalf("force Delete: %v", err)
	}
	if _, err := store.Get(tsk.ID()); err == nil {
		t.Error("expected Get to fail after Delete")
	}
}

func TestDeleteTerminalTask(t *testing.T) {
	store := newTestStore(t)
	tsk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := tsk.Succeed(&config.Result{}); err != nil {
		t.Fatalf("Succeed: %v", err)
	}

	if err := store.Delete(tsk.ID(), false); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Get(tsk.ID()); err == nil {
		t.Error("expected Get to fail after Delete")
	}
}

// TestConcurrentUpdatesAcrossStoreInstancesAreSerialized simulates two
// separate processes (each with its own Store instance, as they would be in
// practice) racing to update the same task: a worker reporting progress and
// a canceller. Every individual update must be applied atomically - no
// update should be silently lost or the file left corrupt.
func TestConcurrentUpdatesAcrossStoreInstancesAreSerialized(t *testing.T) {
	dir := t.TempDir()
	workerStore, err := NewStoreAt(dir)
	if err != nil {
		t.Fatalf("NewStoreAt: %v", err)
	}
	tsk, err := workerStore.Create(CreateOptions{Command: "up"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	const n = 20
	var wg sync.WaitGroup
	for i := range n {
		wg.Go(func() {
			store, err := NewStoreAt(dir)
			if err != nil {
				t.Errorf("NewStoreAt: %v", err)
				return
			}
			store.stateLockTimeout = time.Minute
			if err := store.update(tsk.ID(), func(s *State) {
				s.Step = fmt.Sprintf("step-%d", i)
			}); err != nil {
				t.Errorf("update: %v", err)
			}
		})
	}
	wg.Wait()

	final, err := workerStore.Get(tsk.ID())
	if err != nil {
		t.Fatalf("Get after concurrent updates: %v", err)
	}
	if final.Step == "" {
		t.Error("expected some update's Step to have won, got empty")
	}
}

func TestConcurrentReportsAreRaceSafe(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	reporter := task.Reporter()
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			status.Enter(reporter, status.PhaseBuildingImage, "")
			status.Leave(reporter, status.PhaseBuildingImage, "")
		})
	}
	wg.Wait()

	if _, err := store.Get(task.ID()); err != nil {
		t.Fatalf("Get after concurrent reports: %v", err)
	}
}

// holdWorkerLock claims the task's worker lock and releases it on cleanup, so
// the fd closes even if an assertion fails (an open file can block TempDir
// removal on some platforms).
func holdWorkerLock(t *testing.T, tk *Task) {
	t.Helper()
	if err := tk.HoldWorkerLock(); err != nil {
		t.Fatalf("HoldWorkerLock: %v", err)
	}
	t.Cleanup(func() {
		if err := tk.ReleaseWorkerLock(); err != nil {
			t.Errorf("ReleaseWorkerLock: %v", err)
		}
	})
}

func TestAbandonedIgnoresTaskWithNoWorkerLock(t *testing.T) {
	// No lock file yet: the worker hasn't claimed the task, not abandoned.
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{Command: "up"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if store.Abandoned(state) {
		t.Error("Abandoned(no worker lock) = true, want false")
	}
}

func TestAbandonedIgnoresTerminalTasks(t *testing.T) {
	store := newTestStore(t)
	for _, st := range []Status{StatusSucceeded, StatusFailed} {
		if store.Abandoned(&State{ID: "any", Status: st}) {
			t.Errorf("Abandoned(%s) = true, want false", st)
		}
	}
}

func TestAbandonedTreatsHeldLockAsLive(t *testing.T) {
	// The lock a live worker holds is not acquirable, so the task reads as live.
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{Command: "up"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	holdWorkerLock(t, tk)
	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if store.Abandoned(state) {
		t.Error("Abandoned(held lock) = true, want false")
	}
}

func TestAbandonedDetectsReleasedLock(t *testing.T) {
	// Releasing stands in for the worker dying: the kernel drops the lock the
	// same way, leaving it acquirable while the task is still non-terminal.
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{Command: "up"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := tk.HoldWorkerLock(); err != nil {
		t.Fatalf("HoldWorkerLock: %v", err)
	}
	if err := tk.ReleaseWorkerLock(); err != nil {
		t.Fatalf("ReleaseWorkerLock: %v", err)
	}
	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if !store.Abandoned(state) {
		t.Error("Abandoned(released lock) = false, want true")
	}
}

func TestHoldWorkerLockRejectsSecondWorker(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{Command: "up"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	holdWorkerLock(t, tk)

	// A second worker for the same task must not start alongside the first.
	if err := store.Open(tk.ID()).HoldWorkerLock(); err == nil {
		t.Error("second HoldWorkerLock = nil error, want rejection")
	}
}

// abandonTask creates a task, claims its worker lock, then releases it: the
// kernel frees a dead worker's lock the same way.
func abandonTask(t *testing.T, store *Store) *State {
	t.Helper()
	tk, err := store.Create(CreateOptions{Command: "up"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := tk.HoldWorkerLock(); err != nil {
		t.Fatalf("HoldWorkerLock: %v", err)
	}
	if err := tk.ReleaseWorkerLock(); err != nil {
		t.Fatalf("ReleaseWorkerLock: %v", err)
	}
	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return state
}

func reconcileTask(t *testing.T, store *Store, id string) *State {
	t.Helper()
	state, err := store.ReconcileTask(context.Background(), id)
	if err != nil {
		t.Fatalf("ReconcileTask: %v", err)
	}
	return state
}

func TestReconcileFailsAbandonedTask(t *testing.T) {
	store := newTestStore(t)
	state := abandonTask(t, store)

	reconciled := reconcileTask(t, store, state.ID)

	if reconciled.Status != StatusFailed {
		t.Errorf("status = %s, want %s", reconciled.Status, StatusFailed)
	}
	if reconciled.Error != ErrAbandoned.Error() {
		t.Errorf("error = %q, want %q", reconciled.Error, ErrAbandoned.Error())
	}
}

func TestReconcilePersistsTheFailure(t *testing.T) {
	store := newTestStore(t)
	state := abandonTask(t, store)

	reconcileTask(t, store, state.ID)

	persisted, err := store.Get(state.ID)
	if err != nil {
		t.Fatalf("Get after reconcile: %v", err)
	}
	if persisted.Status != StatusFailed {
		t.Errorf("persisted status = %s, want %s", persisted.Status, StatusFailed)
	}
}

func TestReconcileDoesNotFailARestartedWorker(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{Command: "up"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := tk.HoldWorkerLock(); err != nil {
		t.Fatalf("HoldWorkerLock: %v", err)
	}
	if err := tk.ReleaseWorkerLock(); err != nil {
		t.Fatalf("ReleaseWorkerLock: %v", err)
	}
	stale, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	// A replacement worker takes over mid-reconcile. Holding the lock is what
	// a real worker does; it must not be able to succeed here, because
	// Reconcile still holds it.
	restarted := store.Open(tk.ID())
	claimed := false
	store.afterClaimHook = func() {
		claimed = restarted.HoldWorkerLock() == nil
	}

	reconciled := reconcileTask(t, store, stale.ID)

	if claimed {
		t.Error("a replacement worker acquired the lock during Reconcile")
		if err := restarted.ReleaseWorkerLock(); err != nil {
			t.Errorf("ReleaseWorkerLock: %v", err)
		}
	}
	// With the lock held throughout, the reconcile is the only writer and the
	// abandoned task is correctly failed.
	if reconciled.Status != StatusFailed {
		t.Errorf("status = %s, want %s", reconciled.Status, StatusFailed)
	}
}

func TestReconcileKeepsAWorkerRecordedResult(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{Command: "up"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := tk.HoldWorkerLock(); err != nil {
		t.Fatalf("HoldWorkerLock: %v", err)
	}
	stale, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	// Worker succeeds, then exits (dropping its lock).
	if err := tk.Succeed(nil); err != nil {
		t.Fatalf("Succeed: %v", err)
	}
	if err := tk.ReleaseWorkerLock(); err != nil {
		t.Fatalf("ReleaseWorkerLock: %v", err)
	}

	reconciled := reconcileTask(t, store, stale.ID)

	if reconciled.Status != StatusSucceeded {
		t.Errorf("status = %s, want %s", reconciled.Status, StatusSucceeded)
	}
	if reconciled.Error != "" {
		t.Errorf("error = %q, want empty", reconciled.Error)
	}
}

func TestReconcileLeavesLiveTaskAlone(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{Command: "up"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	holdWorkerLock(t, task)
	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	if got := reconcileTask(t, store, state.ID).Status; got != StatusPending {
		t.Errorf("status = %s, want %s (unchanged)", got, StatusPending)
	}
}

func TestReconcilePreservesCancellationReason(t *testing.T) {
	store := newTestStore(t)
	task, err := store.Create(CreateOptions{Command: "up"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := task.Fail(ErrCanceled); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	state, err := store.Get(task.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}

	reconciled := reconcileTask(t, store, state.ID)
	if reconciled.Error != ErrCanceled.Error() {
		t.Errorf("error = %q, want %q", reconciled.Error, ErrCanceled.Error())
	}
	if reconciled.ErrorCode != string(clierr.CodeCanceled) || reconciled.ErrorHint == "" {
		t.Errorf(
			"cancellation metadata = (%q, %q), want stable code and hint",
			reconciled.ErrorCode,
			reconciled.ErrorHint,
		)
	}
}

func newLiveWorkerTask(t *testing.T, store *Store) *Task {
	t.Helper()
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	holdWorkerLock(t, tk)
	if err := setPIDForTest(tk); err != nil {
		t.Fatalf("setPIDForTest: %v", err)
	}
	return tk
}

func setPIDForTest(tk *Task) error {
	return tk.store.update(tk.id, func(s *State) {
		s.PID = 4242
		s.ProcessTreeIdentity = "test-process-tree-identity"
	})
}

type fakeProcessController struct {
	terminate  func(command.ProcessRef) error
	cleanup    func(command.ProcessRef) error
	cleanupCtx func(context.Context, command.ProcessRef) error
}

func (f fakeProcessController) Terminate(ref command.ProcessRef) error {
	if f.terminate == nil {
		return nil
	}
	return f.terminate(ref)
}

func (f fakeProcessController) CleanupAfterExit(ctx context.Context, ref command.ProcessRef) error {
	if f.cleanupCtx != nil {
		return f.cleanupCtx(ctx, ref)
	}
	if f.cleanup == nil {
		return nil
	}
	return f.cleanup(ref)
}

func setKillProcessForTest(store *Store, worker *Task, fn func(pid, treeName string) error) {
	invoke := func(ref command.ProcessRef) error {
		return fn(strconv.Itoa(ref.PID), ref.TreeID)
	}
	store.processController = fakeProcessController{
		terminate: func(ref command.ProcessRef) error {
			if err := invoke(ref); err != nil {
				return err
			}
			if worker != nil {
				_ = worker.ReleaseWorkerLock()
			}
			return nil
		},
		cleanup: invoke,
	}
}

func setKillProcessWithIdentityForTest(
	store *Store,
	worker *Task,
	fn func(pid, treeName, identity string) error,
) {
	store.processController = fakeProcessController{
		terminate: func(ref command.ProcessRef) error {
			if err := fn(strconv.Itoa(ref.PID), ref.TreeID, ref.Identity); err != nil {
				return err
			}
			if worker != nil {
				_ = worker.ReleaseWorkerLock()
			}
			return nil
		},
		cleanup: func(ref command.ProcessRef) error {
			return fn(strconv.Itoa(ref.PID), ref.TreeID, ref.Identity)
		},
	}
}

func requireCanceledState(t *testing.T, store *Store, id string) {
	t.Helper()
	state, err := store.Get(id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status != StatusFailed ||
		state.Error != ErrCanceled.Error() ||
		state.ErrorCode != string(clierr.CodeCanceled) {
		t.Errorf("unexpected final state: %+v", state)
	}
}

func TestCancelKillFailureRemainsRetryable(t *testing.T) {
	store := newTestStore(t)
	tk := newLiveWorkerTask(t, store)

	killCalls := 0
	setKillProcessForTest(store, tk, func(pid, treeName string) error {
		killCalls++
		if killCalls == 1 {
			return errors.New("boom")
		}
		return nil
	})

	if err := tk.Cancel(); err == nil {
		t.Fatal("first Cancel = nil, want kill failure")
	}
	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status.Terminal() {
		t.Fatalf(
			"task recorded terminal %q while its worker survived the failed kill",
			state.Status,
		)
	}

	if err := tk.Cancel(); err != nil {
		t.Fatalf("retry Cancel: %v", err)
	}
	if killCalls != 3 {
		t.Errorf("process control invoked %d times, want terminate + retry + cleanup", killCalls)
	}
	requireCanceledState(t, store, tk.ID())
}

func TestCancelLegacyLiveWorkerUsesPIDBoundTreeTermination(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	holdWorkerLock(t, tk)
	if err := store.update(tk.ID(), func(state *State) { state.PID = 4242 }); err != nil {
		t.Fatalf("set legacy PID: %v", err)
	}
	var actual killCall
	setKillProcessForTest(store, tk, func(pid, tree string) error {
		actual = killCall{calls: actual.calls + 1, pid: pid, tree: tree}
		return nil
	})
	if err := tk.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if actual.calls != 2 || actual.pid != "4242" || actual.tree != WorkerProcessName(tk.ID()) {
		t.Errorf("kill call = %+v, want terminate and cleanup", actual)
	}
	requireCanceledState(t, store, tk.ID())
}

func TestCancelSuccessfulKillCommitsCanceled(t *testing.T) {
	store := newTestStore(t)
	tk := newLiveWorkerTask(t, store)

	setKillProcessForTest(store, tk, func(pid, treeName string) error {
		state, err := store.Get(tk.ID())
		if err != nil {
			t.Errorf("Get during kill: %v", err)
		}
		if state.Status.Terminal() {
			t.Errorf("task recorded %q before its worker was terminated", state.Status)
		}
		return nil
	})

	if err := tk.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	requireCanceledState(t, store, tk.ID())
}

func TestCancelAwaitsPIDPublication(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	holdWorkerLock(t, tk)

	var killedPID, killedTree string
	setKillProcessForTest(store, tk, func(pid, treeName string) error {
		killedPID, killedTree = pid, treeName
		return nil
	})

	publishPID := make(chan struct{})
	go func() {
		<-publishPID
		if err := setPIDForTest(tk); err != nil {
			t.Errorf("setPIDForTest: %v", err)
		}
	}()

	cancelDone := make(chan error, 1)
	go func() { cancelDone <- tk.Cancel() }()
	waitForCancelRequest(t, store, tk.ID())
	close(publishPID)
	if err := <-cancelDone; err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if killedPID != "4242" {
		t.Errorf("kill pid = %q, want 4242", killedPID)
	}
	if killedTree != WorkerProcessName(tk.ID()) {
		t.Errorf("kill tree = %q, want %q", killedTree, WorkerProcessName(tk.ID()))
	}
	requireCanceledState(t, store, tk.ID())
}

func TestCancelUnpublishedPIDStaysRetryable(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	holdWorkerLock(t, tk)
	if err := tk.BeginLaunch(); err != nil {
		t.Fatalf("BeginLaunch: %v", err)
	}

	t.Cleanup(func() {
		if err := releaseLauncherLock(tk); err != nil {
			t.Errorf("release launcher: %v", err)
		}
	})

	setKillProcessForTest(store, tk, func(pid, treeName string) error {
		t.Error("kill invoked before the worker published a pid")
		return nil
	})

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if err := tk.CancelContext(ctx); err == nil {
		t.Fatal("Cancel = nil, want unpublished-pid error")
	}
	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status.Terminal() {
		t.Fatalf("task recorded terminal %q with no killed worker", state.Status)
	}
}

func TestCancelDeadWorkerStillCleansUpProcessTree(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := tk.HoldWorkerLock(); err != nil {
		t.Fatalf("HoldWorkerLock: %v", err)
	}
	if err := tk.ReleaseWorkerLock(); err != nil {
		t.Fatalf("ReleaseWorkerLock: %v", err)
	}
	if err := setPIDForTest(tk); err != nil {
		t.Fatalf("setPIDForTest: %v", err)
	}

	var actualKill killCall
	setKillProcessForTest(store, tk, func(pid, treeName string) error {
		actualKill.calls++
		actualKill.pid, actualKill.tree = pid, treeName
		return nil
	})

	if err := tk.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	assertKilledTree(t, actualKill, "4242", WorkerProcessName(tk.ID()))
	requireCanceledState(t, store, tk.ID())
}

type killCall struct {
	calls int
	pid   string
	tree  string
}

func assertKilledTree(t *testing.T, actual killCall, wantPID, wantTree string) {
	t.Helper()
	if actual.calls != 1 || actual.pid != wantPID || actual.tree != wantTree {
		t.Errorf(
			"kill calls=(%d, %q, %q), want (1, %q, %q)",
			actual.calls,
			actual.pid,
			actual.tree,
			wantPID,
			wantTree,
		)
	}
}

func TestCancelDeadWorkerCleanupFailureRemainsRetryable(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := tk.HoldWorkerLock(); err != nil {
		t.Fatalf("HoldWorkerLock: %v", err)
	}
	if err := tk.ReleaseWorkerLock(); err != nil {
		t.Fatalf("ReleaseWorkerLock: %v", err)
	}
	if err := setPIDForTest(tk); err != nil {
		t.Fatalf("setPIDForTest: %v", err)
	}
	setKillProcessForTest(store, tk, func(string, string) error {
		return errors.New("descendant cleanup failed")
	})

	if err := tk.Cancel(); err == nil {
		t.Fatal("Cancel = nil, want process-tree cleanup error")
	}
	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status.Terminal() {
		t.Fatalf("task recorded terminal %q despite failed tree cleanup", state.Status)
	}
}

func TestCancelUsesIdentityCleanupWhenWorkerExitsDuringKill(t *testing.T) {
	store := newTestStore(t)
	tk := newLiveWorkerTask(t, store)
	killCalls := 0
	setKillProcessForTest(store, tk, func(string, string) error {
		killCalls++
		if killCalls == 1 {
			if err := tk.ReleaseWorkerLock(); err != nil {
				t.Errorf("ReleaseWorkerLock: %v", err)
			}
			return errors.New("worker exited before tree lookup")
		}
		return nil
	})

	if err := tk.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	if killCalls != 2 {
		t.Errorf("kill calls = %d, want 2 (live attempt and identity cleanup)", killCalls)
	}
	requireCanceledState(t, store, tk.ID())
}

func TestCancelRacingLateSuccessStillWinsAfterSuccessfulTermination(t *testing.T) {
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	holdWorkerLock(t, tk)
	if err := setPIDForTest(tk); err != nil {
		t.Fatalf("setPIDForTest: %v", err)
	}

	setKillProcessForTest(store, tk, func(pid, treeName string) error {
		// The worker reports its own success while the kill unwinds it.
		return tk.Succeed(&config.Result{})
	})

	if err := tk.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}
	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status != StatusFailed || state.Error != ErrCanceled.Error() {
		t.Errorf("late worker success overwrote the accepted cancellation: %+v", state)
	}
}

func TestCancelContextReturnsTheContextErrorFromFallbackCleanup(t *testing.T) {
	store := newTestStore(t)
	tk := newLiveWorkerTask(t, store)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store.processController = fakeProcessController{
		terminate: func(command.ProcessRef) error {
			_ = tk.ReleaseWorkerLock()
			return errors.New("worker job is unavailable while the process is running")
		},
		cleanupCtx: func(ctx context.Context, _ command.ProcessRef) error {
			cancel()
			return ctx.Err()
		},
	}

	err := tk.CancelContext(ctx)

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("CancelContext = %v, want context.Canceled", err)
	}
	if strings.Contains(err.Error(), "is unavailable") {
		t.Fatalf("CancelContext kept the worker job error: %v", err)
	}
}
