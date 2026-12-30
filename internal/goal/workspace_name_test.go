package goal

import (
	"strings"
	"testing"
)

const (
	firstStateDir = "/state/one"
	sameTaskID    = "same-task-name"
)

func TestWorkspaceNameScopesTaskAndState(t *testing.T) {
	first := loop{task: Task{ID: sameTaskID}, stateDir: firstStateDir}
	otherState := loop{task: Task{ID: sameTaskID}, stateDir: "/state/two"}
	otherTask := loop{task: Task{ID: "different-task"}, stateDir: firstStateDir}
	name := first.workspaceName("a1")
	if name == otherState.workspaceName("a1") || name == otherTask.workspaceName("a1") {
		t.Fatal("workspace names did not include the state directory and task identity")
	}
	if name != first.workspaceName("a1") {
		t.Fatal("workspace name was not deterministic")
	}
}

func TestWorkspaceNameLengthAndReadability(t *testing.T) {
	task := loop{task: Task{ID: sameTaskID}, stateDir: firstStateDir}
	name := task.workspaceName("p")
	checkWorkspaceName(t, name, "-p")
	if !strings.HasPrefix(name, "goal-same-task-name-") {
		t.Fatalf("workspace name lost its readable task identity: %q", name)
	}
	long := loop{
		task:     Task{ID: "a-very-long-task-name-that-needs-shortening-at-the-boundary"},
		stateDir: firstStateDir,
	}
	longName := long.workspaceName("c0")
	checkWorkspaceName(t, longName, "-c0")
	if !strings.HasPrefix(longName, "goal-a-very-long-task-name-") {
		t.Fatalf("long task name was not kept readable: %q", longName)
	}
}

func checkWorkspaceName(t *testing.T, name, suffix string) {
	t.Helper()
	if len(name) > len("goal-")+workspaceIDLength+len(suffix) || !workspaceName.MatchString(name) {
		t.Fatalf("workspace name is invalid or too long: %q", name)
	}
}
