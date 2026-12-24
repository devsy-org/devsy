package up

import (
	"errors"
	"os"
	"reflect"
	"testing"

	"github.com/devsy-org/devsy/internal/task"
	"github.com/devsy-org/devsy/pkg/config"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
)

const (
	testRepoArg   = "myrepo"
	testDebugFlag = "--log-level=debug"
)

func TestDetachedArgs_StripsDetachFlag(t *testing.T) {
	got := detachedArgs([]string{testRepoArg, testDetachFlag, testDebugFlag})
	want := []string{testRepoArg, testDebugFlag}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("detachedArgs() = %v, want %v", got, want)
	}
}

func TestDetachedArgs_StripsDetachEqualsValue(t *testing.T) {
	got := detachedArgs([]string{testRepoArg, "--detach=true", testDebugFlag})
	want := []string{testRepoArg, testDebugFlag}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("detachedArgs() = %v, want %v", got, want)
	}
}

func TestDetachedArgs_NoDetachFlagIsUnchanged(t *testing.T) {
	got := detachedArgs([]string{testRepoArg, testDebugFlag})
	want := []string{testRepoArg, testDebugFlag}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("detachedArgs() = %v, want %v", got, want)
	}
}

func TestDetachWorkspaceLabelNormalizesPath(t *testing.T) {
	cmd := &UpCmd{}
	raw := "/tmp/some workspace dir"
	got, err := cmd.detachWorkspaceLabel([]string{raw})
	if err != nil {
		t.Fatalf("detachWorkspaceLabel: %v", err)
	}
	want := workspace2.ToID(raw)
	if got != want {
		t.Errorf("detachWorkspaceLabel() = %q, want %q", got, want)
	}
	if got == raw {
		t.Error("label must be the workspace ID, not the raw path")
	}
}

func TestDetachWorkspaceLabelResolvesCurrentDirectory(t *testing.T) {
	cmd := &UpCmd{}
	got, err := cmd.detachWorkspaceLabel([]string{"."})
	if err != nil {
		t.Fatalf("detachWorkspaceLabel: %v", err)
	}
	cwd, err := os.Getwd()
	if err != nil {
		t.Fatalf("Getwd: %v", err)
	}
	want := workspace2.ToID(cwd)
	if got != want {
		t.Fatalf("detachWorkspaceLabel(.) = %q, want %q", got, want)
	}
}

func TestDetachWorkspaceLabelUsesSourceFlag(t *testing.T) {
	cmd := &UpCmd{}
	cmd.Source = "/tmp/source workspace"
	got, err := cmd.detachWorkspaceLabel(nil)
	if err != nil {
		t.Fatalf("detachWorkspaceLabel: %v", err)
	}
	if want := workspace2.ToID(cmd.Source); got != want {
		t.Fatalf("detachWorkspaceLabel() = %q, want %q", got, want)
	}
}

func TestDetachWorkspaceLabelUsesSnapshotWorkspaceID(t *testing.T) {
	cmd := &UpCmd{FromSnapshot: testSnapshotRef}
	got, err := cmd.detachWorkspaceLabel(nil)
	if err != nil {
		t.Fatalf("detachWorkspaceLabel: %v", err)
	}
	if got != "my-ws" {
		t.Fatalf("detachWorkspaceLabel() = %q, want my-ws", got)
	}
}

func TestOpenTaskExitsWhenAlreadyCanceled(t *testing.T) {
	// DEVSY_HOME redirects the task store on every platform; $HOME alone
	// misses the Windows path manager, which reads %LOCALAPPDATA%.
	t.Setenv("DEVSY_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)

	store, err := task.NewStore()
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	tk, err := store.Create(task.CreateOptions{Command: "up"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := tk.Cancel(); err != nil {
		t.Fatalf("Cancel: %v", err)
	}

	cmd := &UpCmd{taskID: tk.ID()}
	got, err := cmd.openTask()
	if got != nil || !errors.Is(err, task.ErrCanceled) {
		t.Fatalf("openTask() = (%v, %v), want (nil, ErrCanceled)", got, err)
	}

	state, err := store.Get(tk.ID())
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if state.Error != task.ErrCanceled.Error() {
		t.Errorf("openTask overwrote the canceled state: %+v", state)
	}
	assertWorkerLockReleased(t, store, tk.ID())
}

func assertWorkerLockReleased(t *testing.T, store *task.Store, id string) {
	t.Helper()
	lockHolder := store.Open(id)
	if err := lockHolder.HoldWorkerLock(); err != nil {
		t.Fatalf("worker lock remained held after canceled startup: %v", err)
	}
	if err := lockHolder.ReleaseWorkerLock(); err != nil {
		t.Fatalf("release worker lock: %v", err)
	}
}

func TestDetachedArgsRetainsNoStatus(t *testing.T) {
	got := detachedArgs([]string{testDetachFlag, "--no-status", "."})
	if len(got) != 2 || got[0] != "--no-status" || got[1] != "." {
		t.Fatalf("detachedArgs() = %v", got)
	}
}
