package main

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

type landSample struct {
	t    *testing.T
	root string
	repo string
}

func newLandSample(t *testing.T) *landSample {
	t.Helper()
	s := newSample(t)
	repo := filepath.Join(s.root, "project")
	writeFile(t, filepath.Join(repo, ".devsy", "delivery.json"), `{"test": "go vet ./... && go test ./..."}`)
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "name the checks"}} {
		if _, err := git(repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	return &landSample{t: t, root: s.root, repo: repo}
}

type worker struct {
	s    *landSample
	task string
	goal string
	dir  string
}

func (s *landSample) startWorker(task, goal, from string) *worker {
	s.t.Helper()
	dir := filepath.Join(s.root, "workers", task)
	if _, err := git(s.repo, "worktree", "add", "-q", "-b", "work/"+task, dir, from); err != nil {
		s.t.Fatal(err)
	}
	return &worker{s: s, task: task, goal: goal, dir: dir}
}

func (w *worker) work(feedback string) error {
	cmd := exec.Command(os.Getenv("TEAMPLAN"), "standin", "--fixtures", filepath.Join(w.s.root, "agents"), "--as", "worker")
	cmd.Dir = w.dir
	cmd.Env = append(os.Environ(), "DEVSY_TASK_ID="+w.task, "DEVSY_FEEDBACK="+feedback)
	if out, err := cmd.CombinedOutput(); err != nil {
		return errors.New(string(out))
	}
	if _, err := git(w.dir, "add", "-A"); err != nil {
		return err
	}
	_, err := git(w.dir, "commit", "-q", "-m", w.task)
	return err
}

func (w *worker) handIn(extra ...string) (LandRecord, int, error) {
	args := append([]string{
		"land", "--repo", w.dir, "--onto", "team/shop", "--result", "HEAD", "--task", w.task, "--goal", w.goal, "--json",
	}, extra...)
	cmd := exec.Command(os.Getenv("TEAMPLAN"), args...)
	out, err := cmd.Output()
	code := 0
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		code = exit.ExitCode()
	} else if err != nil {
		return LandRecord{}, -1, err
	}
	var record LandRecord
	if err := json.Unmarshal(out, &record); err != nil {
		return LandRecord{}, code, errors.New("no record: " + string(out))
	}
	return record, code, nil
}

func (w *worker) redo(record LandRecord) error {
	if _, err := git(w.dir, "reset", "-q", "--hard", "team/shop"); err != nil {
		return err
	}
	return w.work(record.Reason + "\n" + record.Output + "\n" + record.Advice)
}

func (s *landSample) mustAdd(w *worker, extra ...string) LandRecord {
	s.t.Helper()
	if err := w.work(""); err != nil {
		s.t.Fatal(err)
	}
	record, code, err := w.handIn(extra...)
	if err != nil || code != 0 || record.Outcome != landAdded {
		s.t.Fatalf("%s: outcome %q, exit %d, %v: %s", w.task, record.Outcome, code, err, record.Reason)
	}
	return record
}

func TestCoordinatorWithTwoWorkersWhoseResultsFailTogether(t *testing.T) {
	s := newLandSample(t)
	mainBefore, _ := git(s.repo, "rev-parse", "main")
	price := s.startWorker("price", "Give every item a price", "main")
	s.mustAdd(price, "--from", "main")

	workers := []*worker{
		s.startWorker("discount", "Total after a percentage discount", "team/shop"),
		s.startWorker("tax", "Total with sales tax added", "team/shop"),
	}
	first := make([]LandRecord, len(workers))
	var wg sync.WaitGroup
	for i, w := range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.work(""); err != nil {
				t.Error(err)
				return
			}
			record, _, err := w.handIn()
			if err != nil {
				t.Error(err)
			}
			first[i] = record
		}()
	}
	wg.Wait()

	sentBack := 0
	for i, w := range workers {
		record := first[i]
		t.Logf("%s: %s %s", w.task, record.Outcome, record.Reason)
		if record.Outcome == landAdded {
			continue
		}
		sentBack++
		other := workers[1-i].task
		if record.Outcome != landFailsCombined || record.Check != "test" || !strings.Contains(record.Output, "redeclared") {
			t.Fatalf("%s: expected a combined failure of test naming the clash, got %s / %s / %s", w.task, record.Outcome, record.Check, record.Output)
		}
		if len(record.Since) != 1 || record.Since[0].Task != other || record.Since[0].Goal == "" {
			t.Fatalf("%s: the answer should describe %s as added since its base, got %+v", w.task, other, record.Since)
		}
		if err := w.redo(record); err != nil {
			t.Fatal(err)
		}
		again, code, err := w.handIn()
		if err != nil || code != 0 || again.Outcome != landAdded {
			t.Fatalf("%s after the redo: %s, exit %d, %v: %s %s", w.task, again.Outcome, code, err, again.Reason, again.Output)
		}
	}
	if sentBack != 1 {
		t.Fatalf("exactly one of the two should have been sent back, got %d", sentBack)
	}
	check := filepath.Join(s.root, "final")
	if _, err := git(s.repo, "worktree", "add", "-q", "--detach", check, "team/shop"); err != nil {
		t.Fatal(err)
	}
	if out, code, err := runShell(context.Background(), check, "go vet ./... && go test ./...", nil, ""); err != nil || code != 0 {
		t.Fatalf("the shared branch does not pass: %s", out)
	}
	if mainAfter, _ := git(s.repo, "rev-parse", "main"); mainAfter != mainBefore {
		t.Error("main moved")
	}
	merges, _ := git(s.repo, "log", "--first-parent", "--format=%s", mainBefore+"..team/shop")
	if got := strings.Count(merges, "Add "); got != 3 {
		t.Errorf("expected three additions on the shared branch, got: %s", merges)
	}
}

func TestHandInAnswersAConflictWithWhoGotThereFirst(t *testing.T) {
	s := newLandSample(t)
	s.mustAdd(s.startWorker("price", "Give every item a price", "main"), "--from", "main")
	csv := s.startWorker("csv", "Add a csv format", "team/shop")
	jsonWorker := s.startWorker("json", "Add a json format", "team/shop")
	if err := jsonWorker.work(""); err != nil {
		t.Fatal(err)
	}
	s.mustAdd(csv)
	record, code, err := jsonWorker.handIn()
	if err != nil || code != 2 || record.Outcome != landConflict {
		t.Fatalf("expected a conflict, got %s, exit %d, %v", record.Outcome, code, err)
	}
	if len(record.Files) != 1 || record.Files[0] != "store/format.go" || !strings.Contains(record.Reason, "by csv") {
		t.Fatalf("the answer should name the file and csv: %+v", record)
	}
	if err := jsonWorker.redo(record); err != nil {
		t.Fatal(err)
	}
	if again, _, _ := jsonWorker.handIn(); again.Outcome != landAdded {
		t.Fatalf("after the redo: %s %s", again.Outcome, again.Reason)
	}
	if again, code, _ := jsonWorker.handIn(); again.Outcome != landAlreadyAdded || code != 0 {
		t.Fatalf("handing in twice: %s", again.Outcome)
	}
}

func TestHandInRefusals(t *testing.T) {
	s := newLandSample(t)
	price := s.startWorker("price", "Give every item a price", "main")
	if err := price.work(""); err != nil {
		t.Fatal(err)
	}
	if record, code, _ := price.handIn(); record.Outcome != landRefused || code != 3 {
		t.Fatalf("a missing branch without a start: %s", record.Outcome)
	}
	if record, _, _ := price.handIn("--onto", "main"); record.Outcome != landRefused || !strings.Contains(record.Reason, "checked out") {
		t.Fatalf("a checked-out branch: %s %s", record.Outcome, record.Reason)
	}
	writeFile(t, filepath.Join(price.dir, ".devsy", "delivery.json"), `{"test": "true"}`)
	_, _ = git(price.dir, "commit", "-q", "-am", "weaken the checks")
	if record, _, _ := price.handIn("--from", "main"); record.Outcome != landRefused || !strings.Contains(record.Reason, ".devsy/") {
		t.Fatalf("a result that changes the checks: %s %s", record.Outcome, record.Reason)
	}
}

func TestHandInDoesNotBlameAResultWhenTheBranchItselfFails(t *testing.T) {
	s := newLandSample(t)
	marker := filepath.Join(s.root, "environment-broken")
	check := "env=test ! -e " + marker
	s.mustAdd(s.startWorker("price", "Give every item a price", "main"), "--from", "main", "--check", check)
	csv := s.startWorker("csv", "Add a csv format", "team/shop")
	if err := csv.work(""); err != nil {
		t.Fatal(err)
	}
	writeFile(t, marker, "")
	before, _ := git(s.repo, "rev-parse", "team/shop")
	record, code, _ := csv.handIn("--check", check)
	if record.Outcome != landUnstable || code != 3 {
		t.Fatalf("expected checks_unstable, got %s", record.Outcome)
	}
	if after, _ := git(s.repo, "rev-parse", "team/shop"); after != before {
		t.Error("the shared branch moved")
	}
	_ = os.Remove(marker)
	if again, _, _ := csv.handIn("--check", check); again.Outcome != landAdded {
		t.Fatalf("after the environment is fixed: %s %s", again.Outcome, again.Reason)
	}
}

func TestTwoHandInsAtOnceTakeTurns(t *testing.T) {
	s := newLandSample(t)
	slow := "slow=sleep 1; go vet ./..."
	s.mustAdd(s.startWorker("price", "Give every item a price", "main"), "--from", "main", "--check", slow)
	workers := []*worker{
		s.startWorker("csv", "Add a csv format", "team/shop"),
		s.startWorker("discount", "Total after a percentage discount", "team/shop"),
	}
	records := make([]LandRecord, len(workers))
	var wg sync.WaitGroup
	start := time.Now()
	for i, w := range workers {
		if err := w.work(""); err != nil {
			t.Fatal(err)
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			records[i], _, _ = w.handIn("--check", slow)
		}()
	}
	wg.Wait()
	for i, record := range records {
		if record.Outcome != landAdded {
			t.Fatalf("%s: %s %s", workers[i].task, record.Outcome, record.Reason)
		}
	}
	if records[0].Previous != records[1].Tip && records[1].Previous != records[0].Tip {
		t.Error("the second addition should sit on top of the first")
	}
	if time.Since(start) < 2*time.Second {
		t.Error("the two additions ran at the same time")
	}
}
