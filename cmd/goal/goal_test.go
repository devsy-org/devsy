package goal

import (
	"context"
	"testing"
)

func TestSplitAgent(t *testing.T) {
	cases := map[string][2]string{
		"claude":                    {"claude", ""},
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
	cmd := &runCmd{
		goal:    "Add a footer link",
		source:  t.TempDir(),
		base:    "main",
		agent:   "claude",
		planner: "codex",
		checks: []string{
			"footer=curl -fsS \"$DEVSY_URL/\" | grep -q a=b",
		},
		attempts: 3,
		deliver:  "branch",
	}
	task, err := cmd.task(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if task.ID != "add-a-footer-link" || task.AgentName != "claude" || task.Agent != "" ||
		task.PlannerName != "codex" {
		t.Fatalf("task = %+v", task)
	}
	if task.Workspace == nil || len(task.Checks) != 1 || task.Checks[0].Name != "footer" {
		t.Fatalf("task = %+v", task)
	}
	cmd.checks = []string{"no-command"}
	if _, err := cmd.task(context.Background()); err == nil {
		t.Fatal("a check without a command was accepted")
	}
}
