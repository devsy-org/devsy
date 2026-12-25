package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestHandInThroughTheMCPTool(t *testing.T) {
	s := newLandSample(t)
	price := s.startWorker("price", "Give every item a price", "main")
	if err := price.work(""); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	client := sdkmcp.NewClient(&sdkmcp.Implementation{Name: "stand-in coordinator", Version: "0"}, nil)
	session, err := client.Connect(ctx, &sdkmcp.CommandTransport{Command: exec.Command(os.Getenv("TEAMPLAN"), "mcp")}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = session.Close() }()
	call := func(arguments map[string]any) LandRecord {
		t.Helper()
		result, err := session.CallTool(ctx, &sdkmcp.CallToolParams{Name: "land_result", Arguments: arguments})
		if err != nil || result.IsError || len(result.Content) == 0 {
			t.Fatalf("tool call failed: %v %+v", err, result)
		}
		var record LandRecord
		if err := json.Unmarshal([]byte(result.Content[0].(*sdkmcp.TextContent).Text), &record); err != nil {
			t.Fatal(err)
		}
		return record
	}
	record := call(map[string]any{"repo": price.dir, "onto": "team/shop", "result": "HEAD", "task": "price", "from": "main"})
	if record.Outcome != landAdded {
		t.Fatalf("price: %s %s", record.Outcome, record.Reason)
	}
	discount := s.startWorker("discount", "Total after a percentage discount", "team/shop")
	tax := s.startWorker("tax", "Total with sales tax added", "team/shop")
	for _, w := range []*worker{discount, tax} {
		if err := w.work(""); err != nil {
			t.Fatal(err)
		}
	}
	if record = call(map[string]any{"repo": discount.dir, "onto": "team/shop", "result": "HEAD", "task": "discount", "goal": discount.goal}); record.Outcome != landAdded {
		t.Fatalf("discount: %s %s", record.Outcome, record.Reason)
	}
	record = call(map[string]any{"repo": tax.dir, "onto": "team/shop", "result": "work/tax", "task": "tax"})
	if record.Outcome != landFailsCombined || len(record.Since) != 1 || record.Since[0].Goal != discount.goal || record.Advice == "" {
		t.Fatalf("tax: %+v", record)
	}
}

func TestHandInSurvivesBeingKilledWhileChecking(t *testing.T) {
	s := newLandSample(t)
	price := s.startWorker("price", "Give every item a price", "main")
	if err := price.work(""); err != nil {
		t.Fatal(err)
	}
	started := filepath.Join(s.root, "check-started")
	slow := "slow=touch " + started + "; sleep 30"
	cmd := exec.Command(os.Getenv("TEAMPLAN"), "land", "--repo", price.dir, "--onto", "team/shop", "--from", "main", "--task", "price", "--check", slow)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if _, err := os.Stat(started); err == nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	_ = cmd.Process.Signal(syscall.SIGKILL)
	_ = cmd.Wait()
	tip, _ := git(s.repo, "rev-parse", "team/shop")
	mainTip, _ := git(s.repo, "rev-parse", "main")
	if tip != mainTip {
		t.Fatal("the shared branch moved although the call was killed before its checks finished")
	}
	record, code, err := price.handIn()
	if err != nil || code != 0 || record.Outcome != landAdded {
		t.Fatalf("after the kill: %s, exit %d, %v: %s", record.Outcome, code, err, record.Reason)
	}
}

func TestManyWorkersHandInAtOnce(t *testing.T) {
	const count = 8
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	repo := filepath.Join(root, "project")
	writeFile(t, filepath.Join(repo, "registry.txt"), "# entries\n# end\n")
	writeFile(t, filepath.Join(repo, ".devsy", "delivery.json"),
		`{"test": "test -z \"$(grep -v '^#' registry.txt | sort | uniq -d)\" && test \"$(grep -c '^total ' registry.txt)\" -le 1"}`)
	for _, args := range [][]string{{"init", "-q", "-b", "main"}, {"add", "-A"}, {"commit", "-q", "-m", "base"}} {
		if _, err := git(repo, args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := git(repo, "branch", "team/shop", "main"); err != nil {
		t.Fatal(err)
	}
	s := &landSample{t: t, root: root, repo: repo}
	for i := range count {
		id := fmt.Sprintf("w%d", i)
		writeFile(t, filepath.Join(root, "agents", id+".json"),
			fmt.Sprintf(`[{"insertAfter": {"path": "registry.txt", "after": "# entries\n", "text": "%s\n"}}]`, id))
	}
	var wg sync.WaitGroup
	attempts := make([]int, count)
	for i := range count {
		w := s.startWorker(fmt.Sprintf("w%d", i), "Register a worker", "team/shop")
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := w.work(""); err != nil {
				t.Error(err)
				return
			}
			for attempts[i] = 1; attempts[i] <= count+1; attempts[i]++ {
				record, _, err := w.handIn()
				if err != nil {
					t.Error(err)
					return
				}
				if record.Outcome == landAdded {
					return
				}
				if record.Outcome != landConflict {
					t.Errorf("%s: %s %s", w.task, record.Outcome, record.Reason)
					return
				}
				if err := w.redo(record); err != nil {
					t.Error(err)
					return
				}
			}
			t.Errorf("%s never joined", w.task)
		}()
	}
	wg.Wait()
	text, _ := git(repo, "show", "team/shop:registry.txt")
	for i := range count {
		if strings.Count(text, fmt.Sprintf("w%d\n", i)) != 1 {
			t.Errorf("w%d is not in the result exactly once:\n%s", i, text)
		}
	}
	t.Logf("hand-ins per worker: %v", attempts)
	for i, n := range attempts {
		if n > 2 {
			t.Errorf("w%d needed %d hand-ins; a worker that was sent back should get the next turn", i, n)
		}
	}
}

func TestHandInWithChecksInARealWorkspace(t *testing.T) {
	devsy := os.Getenv("TEAMPLAN_DEVSY")
	if devsy == "" {
		t.Skip("set TEAMPLAN_DEVSY to a devsy program with Docker available")
	}
	s := newLandSample(t)
	t.Cleanup(func() {
		_ = exec.Command(os.Getenv("TEAMPLAN"), "land", "--repo", s.repo, "--onto", "team/shop", "--devsy", devsy, "--remove-workspace").Run()
	})
	s.mustAdd(s.startWorker("price", "Give every item a price", "main"), "--from", "main", "--devsy", devsy)
	s.mustAdd(s.startWorker("discount", "Total after a percentage discount", "team/shop"), "--devsy", devsy)
	tax := s.startWorker("tax", "Total with sales tax added", "team/shop~1")
	if err := tax.work(""); err != nil {
		t.Fatal(err)
	}
	record, _, err := tax.handIn("--devsy", devsy)
	if err != nil || record.Outcome != landFailsCombined || !strings.Contains(record.Output, "redeclared") {
		t.Fatalf("tax: %s %v %s", record.Outcome, err, record.Output)
	}
	if err := tax.redo(record); err != nil {
		t.Fatal(err)
	}
	if again, _, _ := tax.handIn("--devsy", devsy); again.Outcome != landAdded {
		t.Fatalf("tax after the redo: %s %s", again.Outcome, again.Reason)
	}
	setup := s.startWorker("setup", "Set a variable in the container", "team/shop")
	writeFile(t, filepath.Join(setup.dir, ".devcontainer", "devcontainer.json"),
		`{"image": "mcr.microsoft.com/devcontainers/go:1", "containerEnv": {"LAND_MARK": "set"}}`)
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "setup"}} {
		if _, err := git(setup.dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	record, _, err = setup.handIn("--devsy", devsy, "--check", `mark=test "$LAND_MARK" = set`)
	if err != nil || record.Outcome != landAdded {
		t.Fatalf("a result that changes the container setup was checked in the old container: %s %s %s", record.Outcome, record.Reason, record.Output)
	}
	docs := s.startWorker("csv", "Add a csv format", "team/shop")
	if err := docs.work(""); err != nil {
		t.Fatal(err)
	}
	record, _, err = docs.handIn("--devsy", devsy, "--timeout", "4s", "--check", "hang=test -e /tmp/second-run || { touch /tmp/second-run; sleep 611; }")
	if err != nil || record.Outcome == landAdded {
		t.Fatalf("a check that ran too long: %s %v", record.Outcome, err)
	}
	if left, _ := exec.Command("pgrep", "-f", "sleep 611").Output(); len(left) > 0 {
		t.Errorf("the check is still running in the workspace: %s", left)
	}
	if again, _, _ := docs.handIn("--devsy", devsy); again.Outcome != landAdded {
		t.Fatalf("csv after the workspace was replaced: %s %s", again.Outcome, again.Reason)
	}
}

func TestHandInStopsACheckThatNeverEnds(t *testing.T) {
	s := newLandSample(t)
	s.mustAdd(s.startWorker("price", "Give every item a price", "main"), "--from", "main")
	csv := s.startWorker("csv", "Add a csv format", "team/shop")
	if err := csv.work(""); err != nil {
		t.Fatal(err)
	}
	before, _ := git(s.repo, "rev-parse", "team/shop")
	started := time.Now()
	record, code, err := csv.handIn("--timeout", "1s", "--check", "hang=grep -q renderCSV store/format.go && sleep 611 || true")
	if err != nil {
		t.Fatal(err)
	}
	if record.Outcome != landFailsCombined || code != 2 || !strings.Contains(record.Output, "ran longer than 1s") {
		t.Fatalf("expected the result to be sent back for a check that ran too long, got %s: %s", record.Outcome, record.Output)
	}
	if time.Since(started) > 30*time.Second {
		t.Errorf("took %s", time.Since(started))
	}
	if after, _ := git(s.repo, "rev-parse", "team/shop"); after != before {
		t.Error("the shared branch moved")
	}
	var left []byte
	for range 20 {
		if left, _ = exec.Command("pgrep", "-f", "sleep 611").Output(); len(left) == 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if len(left) > 0 {
		t.Errorf("the check is still running: %s", left)
	}
}

func TestHandInDoesNotBlameAResultForACheckThatFailsOnlySometimes(t *testing.T) {
	s := newLandSample(t)
	s.mustAdd(s.startWorker("price", "Give every item a price", "main"), "--from", "main")
	csv := s.startWorker("csv", "Add a csv format", "team/shop")
	if err := csv.work(""); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(s.root, "ran-once")
	check := "sometimes=test -e " + marker + " || { touch " + marker + "; exit 1; }"
	record, code, _ := csv.handIn("--check", check)
	if record.Outcome != landUnstable || code != 3 || !strings.Contains(record.Reason, "passed when run again") {
		t.Fatalf("expected checks_unstable, got %s: %s", record.Outcome, record.Reason)
	}
	if again, _, _ := csv.handIn("--check", check); again.Outcome != landAdded {
		t.Fatalf("second hand-in: %s %s", again.Outcome, again.Reason)
	}
}

func TestHandInStartsOverWhenSomeoneElseMovesTheBranch(t *testing.T) {
	s := newLandSample(t)
	s.mustAdd(s.startWorker("price", "Give every item a price", "main"), "--from", "main")
	person := s.startWorker("person", "A change pushed by hand", "team/shop")
	writeFile(t, filepath.Join(person.dir, "NOTES.md"), "pushed by hand\n")
	for _, args := range [][]string{{"add", "-A"}, {"commit", "-q", "-m", "notes"}} {
		if _, err := git(person.dir, args...); err != nil {
			t.Fatal(err)
		}
	}
	byHand, _ := git(person.dir, "rev-parse", "HEAD")
	csv := s.startWorker("csv", "Add a csv format", "team/shop")
	if err := csv.work(""); err != nil {
		t.Fatal(err)
	}
	marker := filepath.Join(s.root, "moved-once")
	check := "test=go test ./... && { test -e " + marker + " || { touch " + marker + "; git -C " + s.repo + " update-ref refs/heads/team/shop " + byHand + "; }; }"
	record, code, err := csv.handIn("--check", check)
	if err != nil || record.Outcome != landAdded || code != 0 {
		t.Fatalf("expected added after starting over, got %s %s %v", record.Outcome, record.Reason, err)
	}
	if _, err := git(s.repo, "merge-base", "--is-ancestor", byHand, "team/shop"); err != nil {
		t.Error("the change pushed by hand was lost")
	}
	if _, err := os.Stat(filepath.Join(s.repo, ".git", "devsy-land")); err != nil {
		t.Error(err)
	}
	if record.Previous != byHand {
		t.Errorf("checks did not run on top of the change pushed by hand: previous %s", record.Previous)
	}
}
