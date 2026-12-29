package task

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/command"
	"github.com/stretchr/testify/require"
)

const workspaceOne = "ws-1"

const testProcessIdentity = "sess-1"

func TestReconcileTaskStopsWaitingForBusyStateLock(t *testing.T) {
	writer := newTestStore(t)
	reader, err := NewStoreAt(writer.dir)
	require.NoError(t, err)
	tk := createTaskWith(t, writer, CreateOptions{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	reader.afterStateLockBlockedHook = cancel
	err = writer.withLock(tk.ID(), func() error {
		_, readErr := reader.ReconcileTask(ctx, tk.ID())
		return readErr
	})
	require.ErrorIs(t, err, context.Canceled)
	state, err := writer.Get(tk.ID())
	require.NoError(t, err)
	require.Equal(t, StatusPending, state.Status)
}

func TestGetWaitsForWriterWhenRecordTemporarilyMissing(t *testing.T) {
	assertTaskReadWaitsForWriter(t, func(path string) func() {
		previous := path + ".previous"
		require.NoError(t, os.Rename(path, previous))
		return func() { require.NoError(t, os.Rename(previous, path)) }
	})
}

func assertTaskReadWaitsForWriter(t *testing.T, interruptRead func(string) func()) {
	t.Helper()
	writer := newTestStore(t)
	reader, err := NewStoreAt(writer.dir)
	require.NoError(t, err)
	tk, err := writer.Create(CreateOptions{})
	require.NoError(t, err)
	state, err := writer.Get(tk.ID())
	require.NoError(t, err)
	path, err := writer.path(tk.ID())
	require.NoError(t, err)
	blocked := make(chan struct{})
	reader.afterStateLockBlockedHook = func() { close(blocked) }
	type readResult struct {
		state *State
		err   error
	}
	read := make(chan readResult, 1)
	require.NoError(t, writer.withLock(tk.ID(), func() error {
		restore := sync.OnceFunc(interruptRead(path))
		defer restore()
		go func() {
			state, err := reader.Get(tk.ID())
			read <- readResult{state, err}
		}()
		select {
		case <-blocked:
		case result := <-read:
			t.Fatalf("reader bypassed active writer: state=%+v error=%v", result.state, result.err)
		}
		restore()
		state.Phase = "replacement-committed"
		return writer.write(state)
	}))
	result := <-read
	require.NoError(t, result.err)
	require.Equal(t, "replacement-committed", result.state.Phase)
}

func createTaskWith(t *testing.T, store *Store, opts CreateOptions) *Task {
	t.Helper()
	tk, err := store.Create(opts)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	return tk
}

func queryActive(t *testing.T, store *Store, workspaceID, command string) []*State {
	t.Helper()
	active, err := store.ActiveForWorkspace(workspaceID, command)
	if err != nil {
		t.Fatalf("ActiveForWorkspace: %v", err)
	}
	return active
}

func deadWorkerWithProcess(
	t *testing.T,
	store *Store,
	opts CreateOptions,
	ref command.ProcessRef,
) *Task {
	t.Helper()
	tk := createTaskWith(t, store, opts)
	if err := tk.SetProcess(ref); err != nil {
		t.Fatalf("SetProcess: %v", err)
	}
	if err := tk.HoldWorkerLock(); err != nil {
		t.Fatalf("HoldWorkerLock: %v", err)
	}
	if err := tk.ReleaseWorkerLock(); err != nil {
		t.Fatalf("ReleaseWorkerLock: %v", err)
	}
	return tk
}

func TestReconcileStateMarksCrashedWorkerAbandoned(t *testing.T) {
	store := newTestStore(t)
	tk := deadWorkerWithProcess(
		t,
		store,
		CreateOptions{Command: "up", WorkspaceID: workspaceOne},
		command.ProcessRef{
			PID:      4242,
			TreeKind: command.ProcessTreeUnixGroup,
			Identity: testProcessIdentity,
		},
	)

	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if reconciled := store.ReconcileState(state); !reconciled.Status.Terminal() {
		t.Fatalf("ReconcileState status = %q, want terminal", reconciled.Status)
	}

	persisted, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if !persisted.Status.Terminal() {
		t.Fatalf("persisted status = %q, want terminal", persisted.Status)
	}
}

func TestReconcileTaskFinalizesCanceledWorkerAfterCancellationError(t *testing.T) {
	store := newTestStore(t)
	ref := command.ProcessRef{
		PID: 4242, TreeKind: command.ProcessTreeUnixGroup, Identity: testProcessIdentity,
	}
	tk := deadWorkerWithProcess(t, store,
		CreateOptions{Command: "up", WorkspaceID: workspaceOne}, ref,
	)
	_, err := tk.requestCancel()
	require.NoError(t, err)
	cleaned := 0
	store.processController = fakeProcessController{
		cleanup: func(got command.ProcessRef) error {
			require.Equal(t, ref, got)
			cleaned++
			if cleaned == 1 {
				return errors.New("cleanup unavailable")
			}
			return nil
		},
	}
	_, err = store.ReconcileTask(context.Background(), tk.ID())
	require.ErrorContains(t, err, "cleanup unavailable")
	state, err := store.Get(tk.ID())
	require.NoError(t, err)
	require.False(t, state.Status.Terminal())
	require.True(t, state.CancelRequested)

	state, err = store.ReconcileTask(context.Background(), tk.ID())
	require.NoError(t, err)
	require.True(t, state.Canceled())
	require.True(t, state.ProcessCleanupComplete)
	require.Equal(t, 2, cleaned)
}

func TestReconcileStateFinalizesCanceledWorkerAfterExit(t *testing.T) {
	store := newTestStore(t)
	ref := command.ProcessRef{
		PID: 4242, TreeKind: command.ProcessTreeUnixGroup, Identity: testProcessIdentity,
	}
	tk := deadWorkerWithProcess(t, store,
		CreateOptions{Command: "up", WorkspaceID: workspaceOne}, ref,
	)
	state, err := tk.requestCancel()
	require.NoError(t, err)
	store.processController = fakeProcessController{
		cleanup: func(got command.ProcessRef) error {
			require.Equal(t, ref, got)
			return nil
		},
	}
	reconciled := store.ReconcileState(state)
	require.True(t, reconciled.Canceled())
	require.True(t, reconciled.ProcessCleanupComplete)
}

func TestCleanupExitedWorkerTreeTerminatesCrashedWorkerTree(t *testing.T) {
	store := newTestStore(t)
	ref := command.ProcessRef{
		PID:      4242,
		TreeKind: command.ProcessTreeUnixGroup,
		Identity: testProcessIdentity,
	}
	tk := deadWorkerWithProcess(
		t,
		store,
		CreateOptions{Command: "up", WorkspaceID: workspaceOne},
		ref,
	)
	if err := tk.Fail(ErrAbandoned); err != nil {
		t.Fatalf("Fail: %v", err)
	}

	var cleaned []command.ProcessRef
	store.processController = fakeProcessController{
		cleanup: func(got command.ProcessRef) error {
			cleaned = append(cleaned, got)
			return nil
		},
	}
	if err := store.CleanupExitedWorkerTree(context.Background(), tk.ID()); err != nil {
		t.Fatalf("CleanupExitedWorkerTree: %v", err)
	}
	if len(cleaned) != 1 || cleaned[0] != ref {
		t.Fatalf("cleaned = %+v, want the saved reference", cleaned)
	}
	if err := store.CleanupExitedWorkerTree(context.Background(), tk.ID()); err != nil {
		t.Fatalf("repeat CleanupExitedWorkerTree: %v", err)
	}
	if len(cleaned) != 1 {
		t.Fatalf("cleaned = %+v after repeat, want one cleanup", cleaned)
	}
	state, err := store.Get(tk.ID())
	require.NoError(t, err)
	require.True(t, state.ProcessCleanupComplete, "successful cleanup was not persisted")
}

func TestCleanupExitedWorkerTreeSkipsLiveWorker(t *testing.T) {
	store := newTestStore(t)
	tk := createTaskWith(t, store, CreateOptions{Command: "up", WorkspaceID: workspaceOne})
	if err := tk.SetProcess(
		command.ProcessRef{
			PID:      4242,
			TreeKind: command.ProcessTreeUnixGroup,
			Identity: testProcessIdentity,
		},
	); err != nil {
		t.Fatalf("SetProcess: %v", err)
	}
	if err := tk.HoldWorkerLock(); err != nil {
		t.Fatalf("HoldWorkerLock: %v", err)
	}
	t.Cleanup(func() { _ = tk.ReleaseWorkerLock() })

	store.processController = fakeProcessController{
		cleanup: func(command.ProcessRef) error {
			t.Error("cleaned up a live worker's tree")
			return nil
		},
	}
	if err := store.CleanupExitedWorkerTree(context.Background(), tk.ID()); err != nil {
		t.Fatalf("CleanupExitedWorkerTree: %v", err)
	}
}

func TestCleanupExitedWorkerTreeDoesNotReportSuccessWhileLockHeld(t *testing.T) {
	store := newTestStore(t)
	tk := createTaskWith(t, store, CreateOptions{Command: "up", WorkspaceID: workspaceOne})
	if err := tk.SetProcess(command.ProcessRef{
		PID: 4242, TreeKind: command.ProcessTreeUnixGroup, Identity: testProcessIdentity,
	}); err != nil {
		t.Fatalf("SetProcess: %v", err)
	}
	if err := tk.HoldWorkerLock(); err != nil {
		t.Fatalf("HoldWorkerLock: %v", err)
	}
	t.Cleanup(func() { _ = tk.ReleaseWorkerLock() })
	if err := tk.Fail(ErrAbandoned); err != nil {
		t.Fatalf("Fail: %v", err)
	}
	if err := store.CleanupExitedWorkerTree(context.Background(), tk.ID()); err == nil {
		t.Fatal("cleanup reported success while worker lock was held")
	}
}

func TestDeleteKeepsAbandonedTaskWhenTreeCleanupFails(t *testing.T) {
	store := newTestStore(t)
	tk := deadWorkerWithProcess(t, store,
		CreateOptions{Command: "up", WorkspaceID: workspaceOne},
		command.ProcessRef{
			PID:      4242,
			TreeKind: command.ProcessTreeUnixGroup,
			Identity: testProcessIdentity,
		},
	)
	require.NoError(t, tk.Fail(ErrAbandoned))
	store.processController = fakeProcessController{
		cleanup: func(command.ProcessRef) error { return errors.New("cleanup failed") },
	}
	for _, force := range []bool{false, true} {
		require.ErrorContains(t, store.Delete(tk.ID(), force), "cleanup failed")
		_, err := store.Get(tk.ID())
		require.NoError(t, err)
	}
}

func TestCleanupCanceledWorkerTreeReapsLegacyLiveWorker(t *testing.T) {
	store := newTestStore(t)
	tk := createTaskWith(t, store, CreateOptions{Command: "up", WorkspaceID: workspaceOne})
	ref := command.ProcessRef{PID: 4242, TreeKind: command.ProcessTreeLegacyPID}
	require.NoError(t, tk.SetProcess(ref))
	require.NoError(t, tk.HoldWorkerLock())
	t.Cleanup(func() { _ = tk.ReleaseWorkerLock() })
	require.NoError(t, tk.Fail(ErrCanceled))
	terminated := 0
	store.processController = fakeProcessController{
		terminate: func(got command.ProcessRef) error {
			require.Equal(t, ref, got)
			terminated++
			return tk.ReleaseWorkerLock()
		},
		cleanup: func(command.ProcessRef) error {
			t.Fatal("identityless live tree was cleaned without a verified termination")
			return nil
		},
	}
	require.NoError(t, store.CleanupCanceledWorkerTree(context.Background(), tk.ID()))
	require.NoError(t, store.CleanupCanceledWorkerTree(context.Background(), tk.ID()))
	require.Equal(t, 1, terminated)
	state, err := store.Get(tk.ID())
	require.NoError(t, err)
	require.True(t, state.ProcessCleanupComplete)
}

func TestCleanupCanceledWorkerTreeDoesNotClearUnverifiedLegacyRecord(t *testing.T) {
	store := newTestStore(t)
	tk := deadWorkerWithProcess(t, store,
		CreateOptions{Command: "up", WorkspaceID: workspaceOne},
		command.ProcessRef{PID: 4242, TreeKind: command.ProcessTreeLegacyPID},
	)
	require.NoError(t, tk.Fail(ErrCanceled))
	store.processController = fakeProcessController{
		cleanup: func(command.ProcessRef) error { return errors.New("cannot verify descendants") },
	}
	require.ErrorContains(t,
		store.CleanupCanceledWorkerTree(context.Background(), tk.ID()),
		"cannot verify descendants",
	)
	state, err := store.Get(tk.ID())
	require.NoError(t, err)
	require.False(t, state.ProcessCleanupComplete)
}

func TestCleanupCanceledWorkerTreeReturnsExpiredContextBeforeAnyCleanup(t *testing.T) {
	store := newTestStore(t)
	tk := createTaskWith(t, store, CreateOptions{Command: "up", WorkspaceID: workspaceOne})
	require.NoError(t, tk.SetProcess(command.ProcessRef{
		PID: 4242, TreeKind: command.ProcessTreeLegacyPID,
	}))
	require.NoError(t, tk.Fail(ErrCanceled))
	store.processController = fakeProcessController{
		terminate: func(command.ProcessRef) error {
			t.Fatal("an expired context must not terminate the tree")
			return nil
		},
		cleanup: func(command.ProcessRef) error {
			t.Fatal("an expired context must not clean the tree")
			return nil
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), -time.Second)
	defer cancel()

	require.ErrorIs(t, store.CleanupCanceledWorkerTree(ctx, tk.ID()), context.DeadlineExceeded)

	state, err := store.Get(tk.ID())
	require.NoError(t, err)
	require.False(t, state.ProcessCleanupComplete)
}

func TestActiveForWorkspaceFilters(t *testing.T) {
	store := newTestStore(t)

	up := createTaskWith(t, store, CreateOptions{Command: "up", WorkspaceID: workspaceOne})
	_ = createTaskWith(t, store, CreateOptions{Command: "build", WorkspaceID: workspaceOne})
	otherWorkspace := createTaskWith(t, store, CreateOptions{Command: "up", WorkspaceID: "ws-2"})
	terminal := createTaskWith(t, store, CreateOptions{Command: "up", WorkspaceID: workspaceOne})
	if err := terminal.Succeed(nil); err != nil {
		t.Fatalf("Succeed: %v", err)
	}

	active := queryActive(t, store, workspaceOne, "up")
	if len(active) != 1 || active[0].ID != up.ID() {
		t.Errorf("command-filtered match = %+v, want only the live up task", active)
	}
	if all := queryActive(t, store, workspaceOne, ""); len(all) != 2 {
		t.Errorf("unfiltered match = %d, want 2", len(all))
	}
	if none := queryActive(t, store, otherWorkspace.ID(), "up"); len(none) != 0 {
		t.Errorf("task id used as workspace id matched %d tasks, want 0", len(none))
	}
}

func TestActiveForWorkspaceOrdersNewestFirst(t *testing.T) {
	store := newTestStore(t)

	older := createTaskWith(t, store, CreateOptions{Command: "up", WorkspaceID: workspaceOne})
	if err := store.update(older.ID(), func(s *State) {
		s.StartedAt = s.StartedAt.Add(-time.Hour)
	}); err != nil {
		t.Fatalf("backdate: %v", err)
	}
	newer := createTaskWith(t, store, CreateOptions{Command: "up", WorkspaceID: workspaceOne})

	active, err := store.ActiveForWorkspace(workspaceOne, "up")
	if err != nil {
		t.Fatalf("ActiveForWorkspace: %v", err)
	}
	if len(active) != 2 || active[0].ID != newer.ID() || active[1].ID != older.ID() {
		t.Errorf("unexpected order/contents: %+v", active)
	}
}

func TestActiveForWorkspaceDoesNotReconcileAbandonedWorkers(t *testing.T) {
	store := newTestStore(t)
	tk := createTaskWith(t, store, CreateOptions{Command: "up", WorkspaceID: workspaceOne})

	// A worker that claimed then lost its lock died without recording a
	// result; the query must reconcile it instead of reporting it active.
	if err := tk.HoldWorkerLock(); err != nil {
		t.Fatalf("HoldWorkerLock: %v", err)
	}
	if err := tk.ReleaseWorkerLock(); err != nil {
		t.Fatalf("ReleaseWorkerLock: %v", err)
	}

	active, err := store.ActiveForWorkspace(workspaceOne, "up")
	if err != nil {
		t.Fatalf("ActiveForWorkspace: %v", err)
	}
	if len(active) != 1 || active[0].ID != tk.ID() {
		t.Errorf("query omitted unreconciled task: %+v", active)
	}

	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Status.Terminal() {
		t.Errorf("query changed task status to %q", state.Status)
	}
}

func TestActiveForWorkspaceDoesNotCleanAbandonedProcessTree(t *testing.T) {
	store := newTestStore(t)
	state := abandonTask(t, store)
	if err := store.Open(state.ID).SetWorkspaceID(workspaceOne); err != nil {
		t.Fatalf("SetWorkspaceID: %v", err)
	}
	if err := setPIDForTest(store.Open(state.ID)); err != nil {
		t.Fatalf("SetPID: %v", err)
	}

	killCalls := 0
	store.processController = fakeProcessController{
		terminate: func(command.ProcessRef) error { killCalls++; return nil },
		cleanup:   func(command.ProcessRef) error { killCalls++; return nil },
	}

	active, err := store.ActiveForWorkspace(workspaceOne, "up")
	if err != nil {
		t.Fatalf("ActiveForWorkspace: %v", err)
	}
	if len(active) != 1 || active[0].ID != state.ID {
		t.Fatalf("query omitted an unreconciled task: %+v", active)
	}
	if killCalls != 0 {
		t.Errorf("query invoked process cleanup %d times", killCalls)
	}
}

func TestActiveForWorkspaceDoesNotMutateTaskWhenTreeCleanupWouldFail(t *testing.T) {
	store := newTestStore(t)
	state := abandonTask(t, store)
	if err := store.Open(state.ID).SetWorkspaceID(workspaceOne); err != nil {
		t.Fatalf("SetWorkspaceID: %v", err)
	}
	if err := setPIDForTest(store.Open(state.ID)); err != nil {
		t.Fatalf("SetPID: %v", err)
	}
	store.processController = fakeProcessController{
		terminate: func(command.ProcessRef) error { return errors.New("unexpected terminate") },
		cleanup:   func(command.ProcessRef) error { return errors.New("descendant cleanup failed") },
	}

	active, err := store.ActiveForWorkspace(workspaceOne, "up")
	if err != nil {
		t.Fatalf("ActiveForWorkspace: %v", err)
	}
	if len(active) != 1 || active[0].ID != state.ID {
		t.Fatalf("task was excluded after failed tree cleanup: %+v", active)
	}
	if active[0].Status.Terminal() {
		t.Fatalf("task marked terminal %q after failed tree cleanup", active[0].Status)
	}
}

func TestActiveForWorkspaceTreatsLiveWorkerAsActive(t *testing.T) {
	store := newTestStore(t)
	tk := createTaskWith(t, store, CreateOptions{Command: "up", WorkspaceID: workspaceOne})
	holdWorkerLock(t, tk)

	active, err := store.ActiveForWorkspace(workspaceOne, "up")
	if err != nil {
		t.Fatalf("ActiveForWorkspace: %v", err)
	}
	if len(active) != 1 || active[0].ID != tk.ID() {
		t.Errorf("live worker task not reported active: %+v", active)
	}
}

func TestStateNeedsReconciliation(t *testing.T) {
	for _, tc := range []struct {
		name  string
		state *State
		want  bool
	}{
		{name: "nil", state: nil, want: false},
		{name: "pending", state: &State{Status: StatusPending}, want: true},
		{name: "running", state: &State{Status: StatusRunning}, want: true},
		{name: "launch pending", state: &State{Status: StatusRunning, LaunchPending: true}, want: false},
		{name: "succeeded", state: &State{Status: StatusSucceeded}, want: false},
		{name: "failed", state: &State{Status: StatusFailed}, want: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, tc.state.NeedsReconciliation())
		})
	}
}

func TestTaskQueriesRejectUncertainRecords(t *testing.T) {
	for _, failure := range []string{"state-lock", "malformed-state"} {
		t.Run(failure, func(t *testing.T) {
			store := newTestStore(t)
			tk := createTaskWith(t, store, CreateOptions{WorkspaceID: workspaceOne, Command: "up"})
			queries := map[string]func() ([]*State, error){
				"List":               store.List,
				"ForWorkspace":       func() ([]*State, error) { return store.ForWorkspace(workspaceOne, "up") },
				"ActiveForWorkspace": func() ([]*State, error) { return store.ActiveForWorkspace(workspaceOne, "up") },
			}
			check := func() error {
				for name, query := range queries {
					t.Run(name, func(t *testing.T) {
						states, err := query()
						require.Error(t, err)
						require.Nil(t, states)
					})
				}
				return nil
			}
			if failure == "state-lock" {
				store.stateLockTimeout = -time.Nanosecond
				require.NoError(t, store.withLock(tk.ID(), check))
			} else {
				path, err := store.path(tk.ID())
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(path, []byte("{"), 0o600))
				require.NoError(t, check())
			}
		})
	}
}

func TestListOmitsRecordDeletedWhileWaitingForStateLock(t *testing.T) {
	writer := newTestStore(t)
	reader, err := NewStoreAt(writer.dir)
	require.NoError(t, err)
	tk := createTaskWith(t, writer, CreateOptions{})
	path, err := writer.path(tk.ID())
	require.NoError(t, err)
	blocked := make(chan struct{})
	reader.afterStateLockBlockedHook = func() { close(blocked) }
	type result struct {
		states []*State
		err    error
	}
	read := make(chan result, 1)
	require.NoError(t, writer.withLock(tk.ID(), func() error {
		go func() {
			states, err := reader.List()
			read <- result{states, err}
		}()
		select {
		case <-blocked:
		case r := <-read:
			t.Fatalf("listing bypassed writer: %+v", r)
		}
		return os.Remove(path)
	}))
	r := <-read
	require.NoError(t, r.err)
	require.Empty(t, r.states)
}
