package goal

import (
	"context"
	"reflect"
	"testing"

	"github.com/devsy-org/devsy/internal/goal"
)

const builtIn = "claude"

func TestSplitAgent(t *testing.T) {
	cases := map[string][2]string{
		builtIn:                     {builtIn, ""},
		"mine=run-agent --fast":     {"mine", "run-agent --fast"},
		"sh /tmp/a.sh X=1":          {"sh /tmp/a.sh X=1", ""},
		"checker=printf x > y; a=b": {"checker", "printf x > y; a=b"},
	}
	for input, want := range cases {
		name, command := splitAgent(input)
		if name != want[0] || command != want[1] {
			t.Errorf("splitAgent(%q) = %q, %q; want %q, %q", input, name, command, want[0], want[1])
		}
	}
}

func TestSlugFitsATaskID(t *testing.T) {
	got := slug("Show a yearly price of $90 a year on the pricing page, please!")
	if got != "show-a-yearly-price-of-90-a-year-on-the" {
		t.Fatalf("slug = %q", got)
	}
}

func TestTaskFromFlags(t *testing.T) {
	source := t.TempDir()
	cmd := &runCmd{
		goal: "Add a footer link", source: source, base: "main", agent: builtIn, planner: "codex",
		checks:   []string{"footer=curl -fsS \"$DEVSY_URL/\" | grep -q a=b"},
		attempts: 3, deliver: goal.DeliverBranch,
	}
	task, err := cmd.task(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := goal.Task{
		ID: "add-a-footer-link", Goal: "Add a footer link", Source: source, Base: "main",
		AgentName: builtIn, PlannerName: "codex", Deliver: goal.DeliverBranch, MaxAttempts: 3,
		Checks:    []goal.Check{{Name: "footer", Run: "curl -fsS \"$DEVSY_URL/\" | grep -q a=b"}},
		Workspace: &goal.WorkspaceSpec{},
	}
	if !reflect.DeepEqual(task, want) {
		t.Fatalf("task = %+v, want %+v", task, want)
	}
	cmd.checks = []string{"no-command"}
	if _, err := cmd.task(context.Background()); err == nil {
		t.Fatal("a check without a command was accepted")
	}
}
