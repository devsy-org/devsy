package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSecondProcessOnOnePlanIsRefused(t *testing.T) {
	s := newSample(t)
	e := s.engine()
	var second error
	tried := false
	e.OnLoop = func(*State) {
		if tried {
			return
		}
		tried = true
		_, second = s.run(s.engine())
	}
	s.mustComplete(s.run(e))
	if second == nil || !strings.Contains(second.Error(), "another process") {
		t.Fatalf("the second run should have been refused, got %v", second)
	}
	s.mustComplete(s.run(s.engine()))
}

func runParts(t *testing.T, batch, broken int) (*State, int) {
	t.Helper()
	const tasks = 9
	s := newSample(t)
	counter := filepath.Join(s.root, "check-runs")
	s.editPlan(func(p *Plan) {
		p.Parallel = tasks
		p.Batch = batch
		p.Checks = []Check{{Name: "whole", Run: "echo run >> " + counter + "; sleep 0.4; test ! -e broken.txt"}}
		p.Tasks = nil
		for i := range tasks {
			id := fmt.Sprintf("part%d", i)
			p.Tasks = append(p.Tasks, TaskSpec{
				ID: id, Goal: "Add " + id, Agents: []string{"alpha"},
				Checks: []Check{{Name: "exists", Run: "test -e " + id + ".txt", Kind: "goal"}},
			})
			ops := fmt.Sprintf(`[{"write": {"path": "%s.txt", "content": "%s\n"}}]`, id, id)
			if i == broken {
				ops = fmt.Sprintf(`[{"write": {"path": "%s.txt", "content": "%s\n"}}, {"unless": "whole", "write": {"path": "broken.txt", "content": "x\n"}}]`, id, id)
			}
			if i > 0 {
				ops = `[{"sleep": "150ms"},` + ops[1:]
			}
			s.setAgentOps(id, ops)
		}
	})
	state := s.mustComplete(s.run(s.engine()))
	if len(state.Sequence) != tasks {
		t.Fatalf("expected %d tasks in the result, got %d", tasks, len(state.Sequence))
	}
	raw, err := os.ReadFile(counter)
	if err != nil {
		t.Fatal(err)
	}
	return state, strings.Count(string(raw), "run")
}

func TestResultsAreTestedTogether(t *testing.T) {
	_, oneByOne := runParts(t, 1, -1)
	state, together := runParts(t, 9, -1)
	t.Logf("9 tasks, none broken: %d runs of the whole-project check one by one, %d together", oneByOne, together)
	if together > 4 || together >= oneByOne {
		t.Errorf("testing together should need far fewer runs: %d against %d", together, oneByOne)
	}
	if state.count("batch_split") != 0 {
		t.Error("nothing should have been split")
	}
}

func TestFailingBatchIsSplitUntilTheCulpritIsFound(t *testing.T) {
	_, oneByOne := runParts(t, 1, 5)
	state, together := runParts(t, 9, 5)
	t.Logf("9 tasks, one broken: %d runs of the whole-project check one by one, %d together", oneByOne, together)
	if state.count("batch_split") == 0 {
		t.Error("expected the failing batch to be split")
	}
	if state.count("combined_failed") != 1 || state.Tasks["part5"].Attempt != 2 {
		t.Errorf("only part5 should have been sent back once: %d combined failures, part5 attempt %d",
			state.count("combined_failed"), state.Tasks["part5"].Attempt)
	}
	for id, task := range state.Tasks {
		if id != "part5" && task.Attempt != 1 {
			t.Errorf("%s was blamed: %d attempts", id, task.Attempt)
		}
	}
	if together > oneByOne+3 {
		t.Errorf("testing together should not need many more runs: %d against %d", together, oneByOne)
	}
}
