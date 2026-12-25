package main

import (
	"context"
	"errors"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestManyTasksOnSharedFilesWithRandomKills(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	const tasks = 18
	seed := time.Now().UnixNano()
	if fixed := os.Getenv("TEAMPLAN_SEED"); fixed != "" {
		_, _ = fmt.Sscan(fixed, &seed)
	}
	t.Logf("seed %d", seed)
	random := rand.New(rand.NewSource(seed))
	root := t.TempDir()
	project := filepath.Join(root, "project")
	files := []string{"a.txt", "b.txt", "c.txt"}
	for _, file := range files {
		writeFile(t, filepath.Join(project, "registry", file), "# entries\n# end\n")
	}
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "base"}} {
		if _, err := git(project, args...); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("TEAMPLAN_PLAN_DIR", root)
	agent := func(name string) string {
		return `"$TEAMPLAN" standin --fixtures "$TEAMPLAN_PLAN_DIR/agents" --as ` + name
	}
	plan := Plan{
		Name: "stress", Source: "project", Parallel: 6, MaxAttempts: 3, Timeout: "1m",
		Checks: []Check{{Name: "no-duplicates", Run: `test -z "$(cat registry/*.txt | grep -v '^#' | sort | uniq -d)"`}},
		Agents: map[string]string{"alpha": agent("alpha"), "beta": agent("beta")},
	}
	plan.Batch = 1 + random.Intn(5)
	t.Logf("results tested together: up to %d", plan.Batch)
	for i := range tasks {
		id := fmt.Sprintf("t%02d", i)
		file := "registry/" + files[i%len(files)]
		spec := TaskSpec{
			ID: id, Goal: "Register " + id + " in " + file, Agents: []string{"alpha", "beta"},
			Checks: []Check{{Name: "registered", Run: "grep -qx " + id + " " + file, Kind: "goal"}},
		}
		for range 2 {
			if i > 0 && random.Intn(3) == 0 {
				need := fmt.Sprintf("t%02d", random.Intn(i))
				if !strings.Contains(strings.Join(spec.Needs, " "), need) {
					spec.Needs = append(spec.Needs, need)
				}
			}
		}
		plan.Tasks = append(plan.Tasks, spec)
		ops := fmt.Sprintf(`[{"sleep": "%dms"}, {"insertAfter": {"path": %q, "after": "# entries\n", "text": "%s\n"}}]`, random.Intn(400), file, id)
		if random.Intn(4) == 0 {
			ops = `[{"agent": "alpha", "exit": 1},` + ops[1:]
		}
		writeFile(t, filepath.Join(root, "agents", id+".json"), ops)
	}
	planFile := filepath.Join(root, "plan.json")
	writeFile(t, planFile, string(mustJSON(t, plan)))
	dir := filepath.Join(root, "state")

	var state *State
	kills := 0
	for {
		limit := 0
		e := &Engine{Dir: dir, PlanFile: planFile, Out: testWriter{t}}
		if kills < 8 {
			limit = 4 + random.Intn(30)
			start := -1
			e.CrashAfter = func(s *State) bool {
				if start < 0 {
					start = s.Saves
				}
				return s.Saves-start >= limit
			}
			e.CrashAfterPush = func(*State) bool { return random.Intn(12) == 0 }
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		var err error
		state, err = e.Run(ctx)
		cancel()
		if errors.Is(err, errCrash) {
			kills++
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		break
	}
	if state.Outcome != "complete" {
		printStatus(testWriter{t}, state)
		t.Fatalf("outcome %s after %d kills", state.Outcome, kills)
	}
	store := filepath.Join(dir, "team.git")
	all := ""
	for _, file := range files {
		text, err := git(store, "show", state.Head+":registry/"+file)
		if err != nil {
			t.Fatal(err)
		}
		all += text + "\n"
	}
	for i := range tasks {
		id := fmt.Sprintf("t%02d", i)
		if n := strings.Count(all, id+"\n"); n != 1 {
			t.Errorf("%s appears %d times in the result", id, n)
		}
	}
	position := map[string]int{}
	for i, step := range state.Sequence {
		position[step.Task] = i
	}
	for _, spec := range plan.Tasks {
		for _, need := range spec.Needs {
			if position[need] > position[spec.ID] {
				t.Errorf("%s joined before %s, which it needs", spec.ID, need)
			}
		}
	}
	worst := 0
	for _, task := range state.Tasks {
		worst = max(worst, task.Attempt)
	}
	t.Logf("%d tasks, %d kills, %d conflicts, %d rejected, most attempts for one task %d",
		tasks, kills, state.count("conflict"), state.count("rejected"), worst)
}

func writeFile(t *testing.T, file, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
