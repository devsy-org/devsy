package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "teamplan-bin")
	if err != nil {
		panic(err)
	}
	bin := filepath.Join(dir, "teamplan")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		panic(string(out))
	}
	_ = os.Setenv("TEAMPLAN", bin)
	code := m.Run()
	_ = os.RemoveAll(dir)
	os.Exit(code)
}

type sample struct {
	t    *testing.T
	root string
	plan string
	dir  string
}

func newSample(t *testing.T) *sample {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	if err := os.CopyFS(root, os.DirFS(filepath.Join("testdata", "shop"))); err != nil {
		t.Fatal(err)
	}
	project := filepath.Join(root, "project")
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "base"}} {
		if _, err := git(project, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TEAMPLAN_PLAN_DIR", root)
	return &sample{t: t, root: root, plan: filepath.Join(root, "plan.json"), dir: filepath.Join(root, "state")}
}

func (s *sample) editPlan(edit func(*Plan)) {
	s.t.Helper()
	raw, err := os.ReadFile(s.plan)
	if err != nil {
		s.t.Fatal(err)
	}
	var plan Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		s.t.Fatal(err)
	}
	edit(&plan)
	raw, _ = json.MarshalIndent(plan, "", "  ")
	tmp := s.plan + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		s.t.Fatal(err)
	}
	if err := os.Rename(tmp, s.plan); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sample) setAgentOps(task string, ops string) {
	s.t.Helper()
	if err := os.WriteFile(filepath.Join(s.root, "agents", task+".json"), []byte(ops), 0o644); err != nil {
		s.t.Fatal(err)
	}
}

func (s *sample) engine() *Engine {
	return &Engine{Dir: s.dir, PlanFile: s.plan, Out: testWriter{s.t}}
}

func (s *sample) run(e *Engine) (*State, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	return e.Run(ctx)
}

func (s *sample) mustComplete(state *State, err error) *State {
	s.t.Helper()
	if err != nil {
		s.t.Fatal(err)
	}
	if state.Outcome != "complete" {
		s.t.Fatalf("outcome %s", state.Outcome)
	}
	for _, gate := range state.FinalChecks {
		if !gate.Passed {
			s.t.Fatalf("final check %s failed: %s", gate.Name, gate.Detail)
		}
	}
	head, err := git(filepath.Join(s.dir, "team.git"), "rev-parse", "refs/heads/team/shop")
	if err != nil || head != state.Head {
		s.t.Fatalf("team branch is %s, state says %s (%v)", head, state.Head, err)
	}
	seen := map[string]bool{}
	for _, step := range state.Sequence {
		if seen[step.Task] {
			s.t.Fatalf("%s was added twice", step.Task)
		}
		seen[step.Task] = true
	}
	return state
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(p []byte) (int, error) {
	w.t.Log(strings.TrimRight(string(p), "\n"))
	return len(p), nil
}

func statusOf(state *State, id string) string {
	if t := state.Tasks[id]; t != nil {
		return t.Status
	}
	return "missing"
}

func TestPlanBecomesOneTestedResult(t *testing.T) {
	s := newSample(t)
	state := s.mustComplete(s.run(s.engine()))
	if len(state.Sequence) != 6 {
		t.Fatalf("expected 6 tasks in the result, got %d", len(state.Sequence))
	}
	for _, kind := range []string{"conflict", "combined_failed", "rejected", "reassigned"} {
		if state.count(kind) == 0 {
			t.Errorf("expected at least one %s event", kind)
		}
	}
	if state.Tasks["docs"].Agent != "beta" {
		t.Errorf("docs should have ended with beta, got %s", state.Tasks["docs"].Agent)
	}
	source := filepath.Join(s.root, "project")
	before, _ := git(source, "rev-parse", "HEAD")
	if err := cmdKeep([]string{"--dir", s.dir}); err != nil {
		t.Fatal(err)
	}
	kept, _ := git(source, "rev-parse", "team/shop")
	after, _ := git(source, "rev-parse", "HEAD")
	if kept != state.Head || before != after {
		t.Fatalf("keep: branch %s, want %s; HEAD moved from %s to %s", kept, state.Head, before, after)
	}
	if err := cmdKeep([]string{"--dir", s.dir}); err == nil {
		t.Fatal("keep should refuse an existing branch")
	}
}

func TestRestartKeepsFinishedWork(t *testing.T) {
	s := newSample(t)
	first := s.engine()
	first.CrashAfter = func(state *State) bool { return len(state.Sequence) == 2 }
	state, err := s.run(first)
	if !errors.Is(err, errCrash) {
		t.Fatalf("expected the crash hook to stop the run, got %v", err)
	}
	done := map[string]int{}
	for _, step := range state.Sequence {
		done[step.Task] = state.Tasks[step.Task].Runs
	}
	saved, err := loadState(s.dir)
	if err != nil || saved == nil {
		t.Fatal("no saved state after the crash")
	}
	state = s.mustComplete(s.run(s.engine()))
	for id, runs := range done {
		if state.Tasks[id].Runs != runs {
			t.Errorf("%s ran again after the restart (%d runs, was %d)", id, state.Tasks[id].Runs, runs)
		}
	}
	if len(state.Sequence) != 6 {
		t.Fatalf("expected 6 tasks in the result, got %d", len(state.Sequence))
	}
}

func TestRestartBetweenBranchUpdateAndSave(t *testing.T) {
	s := newSample(t)
	first := s.engine()
	first.CrashAfterPush = func(state *State) bool { return len(state.Sequence) == 1 }
	if _, err := s.run(first); !errors.Is(err, errCrash) {
		t.Fatalf("expected the crash hook to stop the run, got %v", err)
	}
	saved, _ := loadState(s.dir)
	if saved.Integrating == nil {
		t.Fatal("the saved state should record the result that was being added")
	}
	state := s.mustComplete(s.run(s.engine()))
	if state.count("restart") == 0 {
		t.Error("expected a restart event")
	}
}

func TestRestartStopsAgentsLeftBehind(t *testing.T) {
	s := newSample(t)
	marker := filepath.Join(s.root, "late-write")
	s.editPlan(func(p *Plan) {
		p.Agents["slow"] = "sleep 4; echo late > " + marker + "; echo late > docs.txt"
		p.Tasks = append(p.Tasks, TaskSpec{ID: "slow", Goal: "Take a while.", Agents: []string{"slow"}})
	})
	cmd := exec.Command(os.Getenv("TEAMPLAN"), "run", "--plan", s.plan, "--dir", s.dir)
	cmd.Env = append(os.Environ(), "TEAMPLAN_CRASH_AFTER_INTEGRATED=1")
	if err := cmd.Run(); err == nil {
		t.Fatal("expected the run to be killed")
	}
	s.editPlan(func(p *Plan) { p.Tasks = p.Tasks[:len(p.Tasks)-1] })
	state := s.mustComplete(s.run(s.engine()))
	if statusOf(state, "slow") != statusDropped {
		t.Errorf("slow is %s", statusOf(state, "slow"))
	}
	time.Sleep(4 * time.Second)
	if _, err := os.Stat(marker); err == nil {
		t.Error("an agent from the stopped run kept working after the restart")
	}
}

func TestPlanChangesMidway(t *testing.T) {
	s := newSample(t)
	var docs TaskSpec
	s.editPlan(func(p *Plan) {
		docs = *p.Task("docs")
		p.Tasks = p.Tasks[:len(p.Tasks)-1]
		p.Tasks = append(p.Tasks, TaskSpec{ID: "changelog", Goal: "Write a changelog.", Needs: []string{"csv", "json", "discount", "tax"}, Agents: []string{"alpha"}})
	})
	e := s.engine()
	changed := false
	e.OnLoop = func(state *State) {
		if changed || statusOf(state, "price") != statusIntegrated {
			return
		}
		changed = true
		s.editPlan(func(p *Plan) {
			p.Tasks = append(p.Tasks[:len(p.Tasks)-1], docs)
		})
	}
	state := s.mustComplete(s.run(e))
	if statusOf(state, "changelog") != statusDropped {
		t.Errorf("changelog should be dropped, is %s", statusOf(state, "changelog"))
	}
	if statusOf(state, "docs") != statusIntegrated {
		t.Errorf("docs should be in the result, is %s", statusOf(state, "docs"))
	}
	if state.Tasks["price"].Runs != 1 {
		t.Errorf("price ran %d times", state.Tasks["price"].Runs)
	}
}

func TestBrokenPlanEditIsRefused(t *testing.T) {
	s := newSample(t)
	e := s.engine()
	changed := false
	e.OnLoop = func(state *State) {
		if changed || statusOf(state, "price") != statusIntegrated {
			return
		}
		changed = true
		s.editPlan(func(p *Plan) { p.Task("price").Needs = []string{"docs"} })
	}
	state := s.mustComplete(s.run(e))
	if state.count("plan_refused") != 1 {
		t.Errorf("expected one refused plan, got %d", state.count("plan_refused"))
	}
}

func TestStuckAgentIsStoppedAndReplaced(t *testing.T) {
	s := newSample(t)
	s.editPlan(func(p *Plan) { p.Timeout = "4s" })
	s.setAgentOps("docs", `[
		{"agent": "alpha", "sleep": "1h"},
		{"agent": "beta", "write": {"path": "docs/formats.md", "content": "text, csv and json\n"}}
	]`)
	state := s.mustComplete(s.run(s.engine()))
	if state.Tasks["docs"].Agent != "beta" || state.Tasks["docs"].Attempt != 2 {
		t.Errorf("docs ended with %s after %d attempts", state.Tasks["docs"].Agent, state.Tasks["docs"].Attempt)
	}
}

func TestTaskThatNeverSucceedsHoldsOnlyItsDependents(t *testing.T) {
	s := newSample(t)
	s.setAgentOps("csv", `[{"exit": 1}]`)
	state, err := s.run(s.engine())
	if err != nil {
		t.Fatal(err)
	}
	if state.Outcome != "partial" {
		t.Fatalf("outcome %s", state.Outcome)
	}
	want := map[string]string{
		"price": statusIntegrated, "json": statusIntegrated, "discount": statusIntegrated, "tax": statusIntegrated,
		"csv": statusBlocked, "docs": statusPending,
	}
	for id, status := range want {
		if statusOf(state, id) != status {
			t.Errorf("%s is %s, want %s", id, statusOf(state, id), status)
		}
	}
	if state.Tasks["docs"].Runs != 0 {
		t.Error("docs ran although csv never finished")
	}
	for _, gate := range state.FinalChecks {
		if !gate.Passed {
			t.Errorf("the partial result fails %s", gate.Name)
		}
	}
	s.setAgentOps("csv", string(mustRead(t, filepath.Join("testdata", "shop", "agents", "csv.json"))))
	s.editPlan(func(p *Plan) { p.Task("csv").Goal += " Use two decimals for prices." })
	s.mustComplete(s.run(s.engine()))
}

func TestChangeOutsideTheTasksPathsIsRejected(t *testing.T) {
	s := newSample(t)
	s.setAgentOps("docs", `[
		{"agent": "alpha", "write": {"path": "README.md", "content": "rewritten\n"}},
		{"write": {"path": "docs/formats.md", "content": "text, csv and json\n"}}
	]`)
	state := s.mustComplete(s.run(s.engine()))
	readme, _ := git(filepath.Join(s.dir, "team.git"), "show", state.Head+":README.md")
	if strings.Contains(readme, "rewritten") {
		t.Error("the out-of-scope edit reached the result")
	}
	if state.Tasks["docs"].Agent != "beta" {
		t.Errorf("docs ended with %s", state.Tasks["docs"].Agent)
	}
}

func TestUnstableChecksStopThePlanWithoutBlamingTasks(t *testing.T) {
	s := newSample(t)
	marker := filepath.Join(s.root, "broken")
	s.editPlan(func(p *Plan) {
		p.Checks = append(p.Checks, Check{Name: "environment", Run: "test ! -e " + marker})
	})
	e := s.engine()
	e.OnLoop = func(state *State) {
		if statusOf(state, "price") == statusIntegrated {
			_ = os.WriteFile(marker, nil, 0o644)
		}
	}
	state, err := s.run(e)
	if err != nil {
		t.Fatal(err)
	}
	if state.Outcome != "checks_unstable" {
		t.Fatalf("outcome %s", state.Outcome)
	}
	for id, task := range state.Tasks {
		if task.Status == statusBlocked || task.Attempt > 1 {
			t.Errorf("%s was blamed: %s after %d attempts", id, task.Status, task.Attempt)
		}
	}
	_ = os.Remove(marker)
	e = s.engine()
	s.mustComplete(s.run(e))
}

func TestQuestionWaitsForAnAnswer(t *testing.T) {
	s := newSample(t)
	s.editPlan(func(p *Plan) {
		p.Agents["asker"] = `if [ -z "$DEVSY_ANSWER" ]; then echo "Which formats count as supported?"; exit 3; fi; mkdir -p docs; echo "text, csv and json: $DEVSY_ANSWER" > docs/formats.md`
		p.Task("docs").Agents = []string{"asker"}
	})
	state, err := s.run(s.engine())
	if err != nil {
		t.Fatal(err)
	}
	if state.Outcome != "partial" || state.Tasks["docs"].Question == "" {
		t.Fatalf("outcome %s, question %q", state.Outcome, state.Tasks["docs"].Question)
	}
	if err := cmdAnswer([]string{"--dir", s.dir, "--task", "docs", "--text", "all listed ones"}); err != nil {
		t.Fatal(err)
	}
	s.mustComplete(s.run(s.engine()))
}

func mustRead(t *testing.T, file string) []byte {
	t.Helper()
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestScopesOverlap(t *testing.T) {
	cases := []struct {
		a, b []string
		want bool
	}{
		{[]string{"docs/**"}, []string{"docs/formats.md"}, true},
		{[]string{"docs/**"}, []string{"docs/api/**"}, true},
		{[]string{"docs/**"}, []string{"store/**"}, false},
		{[]string{"store/*.go"}, []string{"store/item.go"}, true},
		{nil, []string{"store/**"}, false},
	}
	for _, c := range cases {
		if got := scopesOverlap(c.a, c.b); got != c.want {
			t.Errorf("scopesOverlap(%v, %v) = %v", c.a, c.b, got)
		}
	}
}

func TestPlanRejectsCyclesAndUnknownNeeds(t *testing.T) {
	base := Plan{
		Name: "p", Timeout: "1m", Checks: []Check{{Name: "t", Run: "true"}}, Agents: map[string]string{"a": "true"},
		Tasks: []TaskSpec{{ID: "one", Needs: []string{"two"}}, {ID: "two", Needs: []string{"one"}}},
	}
	if err := base.Validate(); err == nil {
		t.Error("a cycle should be refused")
	}
	base.Tasks = []TaskSpec{{ID: "one", Needs: []string{"nine"}}}
	if err := base.Validate(); err == nil {
		t.Error("an unknown need should be refused")
	}
}

func TestPlanInRealWorkspaces(t *testing.T) {
	devsy := os.Getenv("TEAMPLAN_DEVSY")
	if devsy == "" {
		t.Skip("set TEAMPLAN_DEVSY to a devsy program with Docker available")
	}
	s := newSample(t)
	e := s.engine()
	e.Devsy = devsy
	state := s.mustComplete(s.run(e))
	if state.count("conflict") == 0 || state.count("combined_failed") == 0 {
		t.Errorf("expected a conflict and a combined failure, got %d and %d", state.count("conflict"), state.count("combined_failed"))
	}
}

func TestPlanWithTheGoalLoopDoingEachTask(t *testing.T) {
	goalloop := os.Getenv("TEAMPLAN_GOALLOOP")
	if goalloop == "" {
		t.Skip("set TEAMPLAN_GOALLOOP to a built hack/goalloop program")
	}
	s := newSample(t)
	project := filepath.Join(s.root, "project")
	contract := `{"build": "go build ./... && mkdir -p public && go doc -all ./store > public/index.html", "output": "public", "test": "go test ./...", "pages": ["/"]}`
	if err := os.MkdirAll(filepath.Join(project, ".devsy"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".devsy", "delivery.json"), []byte(contract), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".gitignore"), []byte("public/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "delivery contract"}} {
		if _, err := git(project, args...); err != nil {
			t.Fatal(err)
		}
	}
	s.editPlan(func(p *Plan) {
		for i := range p.Tasks {
			if p.Tasks[i].ID != "docs" {
				p.Tasks[i].Pages = []string{"/"}
			}
		}
	})
	e := s.engine()
	e.Runner = &externalRunner{command: shQuote(goalloop) + " run", dir: s.dir}
	state := s.mustComplete(s.run(e))
	if len(state.Sequence) != 6 {
		t.Fatalf("expected 6 tasks in the result, got %d", len(state.Sequence))
	}
}

func mustJSON(t *testing.T, value any) []byte {
	t.Helper()
	raw, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
