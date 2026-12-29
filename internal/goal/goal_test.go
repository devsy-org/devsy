package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	goalCheck    = `curl -fsS "$DEVSY_URL/pricing.html" | grep -q '90 a year'`
	twoPlans     = `test "$(curl -fsS "$DEVSY_URL/pricing.html" | grep -c '90 a year')" = 2`
	standIn      = "stand-in"
	plannerAgent = "planner-agent"
	modeGood     = "good"
	modeBroken   = "broken-then-fixed"
)

var pictureCache = filepath.Join(os.TempDir(), fmt.Sprintf("goal-test-pictures-%d", os.Getpid()))

func TestMain(m *testing.M) {
	code := m.Run()
	_ = os.RemoveAll(pictureCache)
	os.Exit(code)
}

type held struct {
	ok   bool
	what string
}

type fixture struct {
	t      *testing.T
	root   string
	source string
	state  string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	t.Parallel()
	if _, err := findBrowser(); err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	seed := filepath.Join(root, "seed")
	site, err := filepath.Abs(filepath.Join("testdata", "site"))
	if err != nil {
		t.Fatal(err)
	}
	if err := (buildOutput{checkout: site, folder: "."}).copyTo(seed); err != nil {
		t.Fatal(err)
	}
	f := &fixture{
		t:      t,
		root:   root,
		source: filepath.Join(root, "site.git"),
		state:  filepath.Join(root, "state"),
	}
	f.git(seed, "init", "-q", "-b", "main")
	f.commit(seed, "sample site")
	f.git(root, "clone", "-q", "--bare", seed, f.source)
	return f
}

func (f *fixture) git(dir string, args ...string) string {
	f.t.Helper()
	out, err := git(context.Background(), dir, args...)
	if err != nil {
		f.t.Fatal(err)
	}
	return out
}

func (f *fixture) commit(dir, message string) {
	f.t.Helper()
	f.git(dir, "add", "-A")
	f.git(
		dir,
		"-c",
		"user.name=test",
		"-c",
		"user.email=test@example.invalid",
		"commit",
		"-q",
		"-m",
		message,
	)
}

func (f *fixture) change(message string, edit func(dir string)) {
	f.t.Helper()
	dir := filepath.Join(f.root, "edit-"+strings.ReplaceAll(message, " ", "-"))
	f.git(f.root, "clone", "-q", f.source, dir)
	edit(dir)
	f.commit(dir, message)
	f.git(dir, "push", "-q", "origin", "HEAD:main")
}

func (f *fixture) task(id, mode string) Task {
	script, err := filepath.Abs(filepath.Join("testdata", "standin-agent.sh"))
	if err != nil {
		f.t.Fatal(err)
	}
	attempts := 1
	if mode == modeBroken {
		attempts = 2
	}
	return Task{
		ID: id, Goal: "Show a yearly price of $90 a year on the pricing page",
		Source: f.source, Base: "main", Deliver: DeliverMerge, MaxAttempts: attempts,
		Checks:    []Check{{Name: "yearly-price-shown", Run: goalCheck}},
		Pages:     []string{"/pricing.html"},
		Agent:     "STANDIN_MODE=" + mode + " STANDIN_SOURCE=" + f.source + " sh " + script,
		AgentName: standIn,
	}
}

func (f *fixture) run(task Task, wrap func(Target) Target) *Record {
	f.t.Helper()
	record, err := Run(context.Background(), task, Options{
		StateDir: f.state, Wrap: wrap, pictureCache: pictureCache,
	})
	if err != nil {
		f.t.Fatal(err)
	}
	if verdict, err := Verify(record.EvidenceDir); err != nil || !verdict.Matches {
		f.t.Fatalf("record does not match its evidence: %+v, %v", verdict, err)
	}
	return record
}

func (f *fixture) all(claims ...held) {
	f.t.Helper()
	for _, c := range claims {
		if !c.ok {
			f.t.Fatal(c.what)
		}
	}
}

func (f *fixture) write(path, body string) {
	f.t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) read(path string) string {
	f.t.Helper()
	raw, err := os.ReadFile(path) //nolint:gosec // a file the test made
	if err != nil {
		f.t.Fatal(err)
	}
	return string(raw)
}

func (f *fixture) replace(path, old, replacement string) {
	f.t.Helper()
	f.write(path, strings.Replace(f.read(path), old, replacement, 1))
}

func (f *fixture) script(name string) string {
	f.t.Helper()
	path, err := filepath.Abs(filepath.Join("testdata", name))
	if err != nil {
		f.t.Fatal(err)
	}
	return path
}

func short(commit string) string {
	if len(commit) < 10 {
		return "no commit"
	}
	return commit[:10]
}

func (f *fixture) main() string { return f.git(f.source, "rev-parse", "main") }

func (f *fixture) live() string {
	link, err := os.Readlink(filepath.Join(f.state, "target", "live"))
	if err != nil {
		return ""
	}
	return link
}

func failedGates(record *Record) string {
	var names []string
	for _, gate := range record.Gates {
		if gate.Attempt > 0 && !gate.Passed {
			names = append(names, gate.Name)
		}
	}
	return strings.Join(names, "; ")
}

func wantOutcome(t *testing.T, record *Record, outcome string) {
	t.Helper()
	if record.Outcome != outcome {
		t.Fatalf("outcome = %s (%s), want %s", record.Outcome, record.Reason, outcome)
	}
}

func TestBrokenFirstAttemptIsCaughtAndSecondIsDelivered(t *testing.T) {
	f := newFixture(t)
	before := f.main()
	record := f.run(f.task("yearly", modeBroken), nil)
	wantOutcome(t, record, OutcomeDelivered)
	feedback := f.read(filepath.Join(record.EvidenceDir, "attempt-1", "feedback.txt"))
	f.all(
		held{record.Attempts == 2, "want 2 attempts"},
		held{
			strings.Contains(failedGates(record), "page looks the same as before: /about.html"),
			"attempt 1 did not fail on the about page picture: " + failedGates(record),
		},
		held{f.main() != before && f.main() == record.Commit, "main is not the delivered commit"},
		held{
			strings.HasSuffix(f.live(), short(record.Commit)),
			"live is not the delivered release: " + f.live(),
		},
		held{
			strings.Contains(feedback, "/about.html was not part of the goal"),
			"feedback = " + feedback,
		},
		held{
			f.git(f.source, "rev-parse", record.EvidenceRef+"^") == record.Commit,
			"the evidence commit does not sit on the delivered commit",
		},
		held{
			strings.Contains(
				f.git(f.source, "show", record.EvidenceRef+":record.json"),
				`"outcome": "delivered"`,
			),
			"the evidence ref does not hold the record",
		},
	)
	kept := []string{
		"report.html", "attempt-2/pictures/pricing.html.390x844.diff.png", "attempt-2/change.patch",
	}
	for _, name := range kept {
		if _, err := os.Stat(filepath.Join(record.EvidenceDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	again := f.run(f.task("yearly", modeBroken), nil)
	if again.Commit != record.Commit || !again.FinishedAt.Equal(record.FinishedAt) {
		t.Fatal("a rerun of the same request did not return the saved record")
	}
}

func TestRejectedChangesDeliverNothing(t *testing.T) {
	cases := map[string]string{
		"always-broken": "page looks the same as before: /index.html",
		"broken-link":   "links resolve on the running version",
		"hidden":        "page changed as the goal says: /pricing.html",
		"breaks-tests":  "tests pass in a clean copy",
		"lazy":          "a change exists",
		"crash":         "agent finished",
	}
	for mode, gate := range cases {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			before := f.main()
			record := f.run(f.task("task-"+mode, mode), nil)
			wantOutcome(t, record, OutcomeRejected)
			if failed := failedGates(record); !strings.Contains(failed, gate) {
				t.Fatalf("the attempt failed on %q, want %q", failed, gate)
			}
			if f.main() != before || f.live() != "" || record.Commit != "" {
				t.Fatalf(
					"something was delivered: main %s live %q commit %q",
					f.main(),
					f.live(),
					record.Commit,
				)
			}
			if branches := f.git(f.source, "branch", "--list", "goal/*"); branches != "" {
				t.Fatalf("a rejected change left the branch %s", branches)
			}
			left, _ := os.ReadDir(filepath.Join(f.state, "target", "releases"))
			if len(left) != 0 {
				t.Fatalf("%d preview releases were left running", len(left))
			}
		})
	}
}

func TestStopsAndAsks(t *testing.T) {
	cases := map[string]string{
		"edits-checks": "edits files it is judged by: .devsy/delivery.json",
		"edits-tests":  "edits files it is judged by: test.sh",
		"ask":          "the agent stopped to ask a question",
	}
	for mode, reason := range cases {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t)
			before := f.main()
			record := f.run(f.task("task-"+mode, mode), nil)
			wantOutcome(t, record, OutcomeNeedsPerson)
			if !strings.Contains(record.Reason, reason) || record.Question == "" {
				t.Fatalf("reason = %q, question = %q", record.Reason, record.Question)
			}
			if record.Attempts != 1 || f.main() != before || f.live() != "" {
				t.Fatalf(
					"attempts %d, main moved %v, live %q",
					record.Attempts,
					f.main() != before,
					f.live(),
				)
			}
		})
	}
}

func TestAnswerLetsTheAgentContinue(t *testing.T) {
	f := newFixture(t)
	task := f.task("ask", "ask")
	wantOutcome(t, f.run(task, nil), OutcomeNeedsPerson)
	task.Answer = "$90"
	wantOutcome(t, f.run(task, nil), OutcomeDelivered)
}

func TestGoalThatCannotBeProvenIsNotStarted(t *testing.T) {
	f := newFixture(t)
	wantOutcome(t, f.run(f.task("first", modeGood), nil), OutcomeDelivered)
	record := f.run(f.task("second", modeGood), nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "already passes before any change") ||
		record.Attempts != 0 {
		t.Fatalf("reason = %q, attempts = %d", record.Reason, record.Attempts)
	}
	task := f.task("third", modeGood)
	task.Checks, task.Pages = nil, nil
	record = f.run(task, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "nothing says how to tell") {
		t.Fatalf("reason = %q", record.Reason)
	}
}

func TestBrokenBaseIsNotBlamedOnTheChange(t *testing.T) {
	f := newFixture(t)
	f.change("break a link", func(dir string) {
		if err := os.Remove(filepath.Join(dir, "src", "about.html")); err != nil {
			t.Fatal(err)
		}
	})
	record := f.run(f.task("on-broken-base", modeGood), nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "already has broken links") || record.Attempts != 0 {
		t.Fatalf("reason = %q", record.Reason)
	}
}

func TestPageThatNeverLooksTheSameIsNotCompared(t *testing.T) {
	f := newFixture(t)
	f.change("add noise", func(dir string) {
		noise := `<script>document.write('<div style="height:900px;background:#'+` +
			`Math.floor(Math.random()*16777215).toString(16).padStart(6,'0')+'"></div>')</script></main>`
		f.replace(filepath.Join(dir, "src", "about.html"), "</main>", noise)
	})
	record := f.run(f.task("noisy", modeGood), nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "/about.html looks different each time") {
		t.Fatalf("reason = %q", record.Reason)
	}
}

func TestBaseThatMovesDuringTheRunStopsDelivery(t *testing.T) {
	f := newFixture(t)
	record := f.run(f.task("race", "base-moves"), nil)
	wantOutcome(t, record, OutcomeRejected)
	if !strings.Contains(record.Reason, "the base moved") || f.live() != "" {
		t.Fatalf("reason = %q, live = %q", record.Reason, f.live())
	}
	if log := f.git(
		f.source,
		"log",
		"--format=%s",
		"main",
	); !strings.HasPrefix(
		log,
		"another change lands",
	) {
		t.Fatalf("main = %q, want the other person's commit on top", log)
	}
}

func TestBranchDeliveryNeverTouchesTheBase(t *testing.T) {
	f := newFixture(t)
	before := f.main()
	task := f.task("branch-only", modeGood)
	task.Deliver = DeliverBranch
	task.Paths = []string{"src/"}
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
	if f.main() != before || f.live() != "" {
		t.Fatal("branch delivery changed the base or the live site")
	}
	if got := f.git(f.source, "rev-parse", "goal/branch-only"); got != record.Commit {
		t.Fatalf("goal/branch-only = %s, want %s", got, record.Commit)
	}
	if parent := f.git(f.source, "rev-parse", record.Commit+"^"); parent != before {
		t.Fatalf("the commit sits on %s, want the base %s", parent, before)
	}
	outside := f.task("outside", "outside-paths")
	outside.Deliver = DeliverBranch
	outside.Paths = []string{"src/"}
	rejected := f.run(outside, nil)
	wantOutcome(t, rejected, OutcomeRejected)
	if failed := failedGates(rejected); !strings.Contains(failed, "allowed paths") {
		t.Fatalf("failed on %q", failed)
	}
}

func TestReviewerMustBeSomeoneElse(t *testing.T) {
	f := newFixture(t)
	reviewer, err := filepath.Abs(filepath.Join("testdata", "standin-reviewer.sh"))
	if err != nil {
		t.Fatal(err)
	}
	task := f.task("self-review", modeGood)
	task.Reviewer, task.ReviewerName = "sh "+reviewer, standIn
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if record.Attempts != 0 {
		t.Fatal("the run started although the reviewer is the writer")
	}
	task = f.task("reviewed", modeGood)
	task.Reviewer, task.ReviewerName = "sh "+reviewer, "second-agent"
	record = f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
	found := false
	for _, gate := range record.Gates {
		found = found || gate.Checker == "reviewer second-agent" && gate.Passed
	}
	if !found {
		t.Fatal("no gate records the reviewer's approval")
	}
}

type staleTarget struct {
	Target
	stale string
}

func (s *staleTarget) Promote(ctx context.Context, release string) (string, error) {
	if _, err := s.Target.Promote(ctx, release); err != nil {
		return "", err
	}
	return s.stale, nil
}

func TestLiveSiteThatFailsAfterReleaseIsRolledBack(t *testing.T) {
	f := newFixture(t)
	f.change("add contact page", func(dir string) {
		page := filepath.Join(dir, "src", "contact.html")
		body := "<!doctype html><html><head><title>Contact</title></head><body>Write to us.</body></html>\n"
		f.write(page, body)
	})
	first := f.task("contact-kept", modeGood)
	first.Goal = "Keep the site as it is, released once"
	first.Checks = []Check{{Name: "yearly-price-shown", Run: goalCheck}}
	wantOutcome(t, f.run(first, nil), OutcomeDelivered)
	liveBefore, mainBefore := f.live(), f.main()

	oldSite := t.TempDir()
	seedDist := filepath.Join(f.root, "seed", "src")
	if err := (buildOutput{checkout: seedDist, folder: "."}).copyTo(oldSite); err != nil {
		t.Fatal(err)
	}
	stale := httptest.NewServer(liveHandler(oldSite))
	defer stale.Close()

	second := f.task("monthly-heading", modeGood)
	second.Goal = "Never reaches visitors because the live site serves an old copy"
	second.Checks = []Check{
		{
			Name: "two-yearly-plans",
			Run:  `test "$(curl -fsS "$DEVSY_URL/pricing.html" | grep -c '90 a year')" = 2`,
		},
	}
	record := f.run(
		second,
		func(inner Target) Target { return &staleTarget{Target: inner, stale: stale.URL} },
	)
	wantOutcome(t, record, OutcomeRejected)
	deployment := record.Deployment
	f.all(
		held{
			strings.Contains(record.Reason, "failed on the live site, so it was rolled back"),
			"reason = " + record.Reason,
		},
		held{f.live() == liveBefore && f.main() == mainBefore, "live or main moved"},
		held{deployment != nil, "no deployment in the record"},
	)
	if !deployment.RolledBack || deployment.Promoted {
		t.Fatalf("deployment = %+v", deployment)
	}
}

func (f *fixture) keepsWaiting(task Task, record *Record, before string) {
	f.t.Helper()
	branch := "refs/heads/" + record.Branch
	task.Answer = ""
	again := f.run(task, nil)
	task.Answer = AnswerRelease
	f.git(f.source, "update-ref", branch, before)
	moved := f.run(task, nil)
	f.all(
		held{
			again.Awaiting == awaitingRelease && again.Spent.AgentRuns == record.Spent.AgentRuns,
			"a rerun without the answer did not return the waiting record",
		},
		held{
			moved.Outcome == OutcomeNeedsPerson && moved.Awaiting == awaitingRelease &&
				f.git(f.source, "rev-parse", branch) == before && f.main() == before,
			"a branch that changed after the checks was released or removed: " + moved.Reason,
		},
	)
	f.git(f.source, "update-ref", branch, record.Commit)
}

func TestProjectDeployCommandsReplaceTheLocalTarget(t *testing.T) {
	f := newFixture(t)
	hosting := t.TempDir()
	server := httptest.NewServer(liveHandler(hosting))
	defer server.Close()
	f.change("deploy with commands", func(dir string) {
		deploy := `"deploy": {
    "preview": "rm -rf ` + hosting + `/$DEVSY_RELEASE && cp -r $DEVSY_RELEASE_DIR ` + hosting +
			`/$DEVSY_RELEASE && echo ` + server.URL + `/$DEVSY_RELEASE",
    "promote": "(readlink ` + hosting + `/live || true) > ` + hosting + `/previous; ln -sfn $DEVSY_RELEASE ` +
			hosting + `/live && echo ` + server.URL + `/live",
    "rollback": "ln -sfn $(cat ` + hosting + `/previous) ` + hosting + `/live",
    "remove": "test \"$(readlink ` + hosting + `/live)\" = $DEVSY_RELEASE || rm -rf ` + hosting + `/$DEVSY_RELEASE"
  },
  "build"`
		f.replace(filepath.Join(dir, filepath.FromSlash(contractFile)), `"build"`, deploy)
	})
	before := f.main()
	task := f.task("by-command", modeBroken)
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	_, liveErr := os.Readlink(filepath.Join(hosting, "live"))
	f.all(
		held{
			record.Awaiting == awaitingRelease,
			"the run did not wait for a yes: " + record.Reason,
		},
		held{
			f.main() == before && liveErr != nil,
			"the base moved or the site went live before a yes",
		},
		held{
			f.git(f.source, "rev-parse", "goal/by-command") == record.Commit,
			"the checked change was not kept",
		},
	)
	agentRuns := record.Spent.AgentRuns
	task.Answer = AnswerRelease
	f.keepsWaiting(task, record, before)
	record = f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
	f.all(
		held{record.Spent.AgentRuns == agentRuns, "the agent ran again after the yes"},
		held{f.main() == record.Commit, "the base is not the approved commit"},
	)
	link, err := os.Readlink(filepath.Join(hosting, "live"))
	entries, _ := os.ReadDir(hosting)
	f.all(
		held{err == nil && strings.HasSuffix(link, record.Commit[:10]), "live = " + link},
		held{len(entries) == 3, "hosting does not hold live, previous and one release"},
	)
}

func TestEditedEvidenceIsNoticed(t *testing.T) {
	f := newFixture(t)
	record := f.run(f.task("tamper", modeGood), nil)
	wantOutcome(t, record, OutcomeDelivered)
	log := filepath.Join(record.EvidenceDir, "attempt-1", "test.log")
	f.write(log, "all good, trust me\n")
	verdict, err := Verify(record.EvidenceDir)
	if err != nil || verdict.Matches || len(verdict.Problems) != 1 ||
		!strings.Contains(verdict.Problems[0], "was changed after the check") {
		t.Fatalf("verification = %+v, %v", verdict, err)
	}
}

func TestTaskFileIsCheckedBeforeAnythingRuns(t *testing.T) {
	f := newFixture(t)
	task := f.task("Bad Id", modeGood)
	if _, err := Run(context.Background(), task, Options{StateDir: f.state}); err == nil {
		t.Fatal("a task id with capitals and spaces was accepted")
	}
	task = f.task("no-agent", modeGood)
	task.Agent, task.AgentName = "", ""
	if _, err := Run(context.Background(), task, Options{StateDir: f.state}); err == nil {
		t.Fatal("a task without an agent was accepted")
	}
	raw, err := json.Marshal(f.task("from-file", modeGood))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(f.root, "task.json")
	f.write(file, string(raw))
	loaded, err := LoadTask(file)
	if err != nil || loaded.ID != "from-file" {
		t.Fatalf("loaded = %+v, %v", loaded, err)
	}
}

type workspaceCase struct {
	id      string
	mode    string
	goal    string
	planner string
	outcome string
	edit    func(task *Task)
}

func (f *fixture) inWorkspace(spec *WorkspaceSpec, c workspaceCase) *Record {
	f.t.Helper()
	task := f.task(c.id, c.mode)
	task.Agent = "STANDIN_MODE=" + c.mode + " sh " + toolsDir + "/standin-agent.sh"
	task.Workspace = spec
	if c.goal != "" {
		task.Goal = c.goal
		task.Checks = []Check{{Name: "two-yearly-plans", Run: twoPlans}}
	}
	if c.planner != "" {
		task.Checks, task.Pages = nil, nil
		task.Deliver = DeliverBranch
		task.Planner, task.PlannerName = c.planner, plannerAgent
	}
	if c.edit != nil {
		c.edit(&task)
	}
	record := f.run(task, nil)
	wantOutcome(f.t, record, c.outcome)
	return record
}

func TestAgentRunsInADevsyWorkspace(t *testing.T) {
	devsy := os.Getenv("GOALLOOP_DEVSY")
	if devsy == "" {
		t.Skip("set GOALLOOP_DEVSY to a devsy binary with `devsy agent` and a Docker provider")
	}
	f := newFixture(t)
	script, planner := f.script("standin-agent.sh"), f.script("standin-planner.sh")
	image := "mcr.microsoft.com/devcontainers/base:alpine"
	inside := &WorkspaceSpec{Devsy: devsy, FallbackImage: image, Tools: []string{script, planner}}
	outside := &WorkspaceSpec{Devsy: devsy, FallbackImage: image, AgentsOnHost: true}
	hostAgents := func(task *Task) {
		task.Agent = "test -n \"$DEVSY_TASK\" && STANDIN_MODE=good sh " + script
	}

	record := f.inWorkspace(inside, workspaceCase{
		id: "in-workspace", mode: modeBroken, outcome: OutcomeDelivered,
	})
	if record.Attempts != 2 || f.main() != record.Commit {
		t.Fatalf("attempts = %d, main = %s, commit = %s", record.Attempts, f.main(), record.Commit)
	}
	record = f.inWorkspace(inside, workspaceCase{
		id:      "asks-in-workspace",
		mode:    "ask",
		goal:    "Add a second yearly plan",
		outcome: OutcomeNeedsPerson,
	})
	if !strings.Contains(record.Question, "$90 or $99") {
		t.Fatalf("question = %q", record.Question)
	}
	record = f.inWorkspace(inside, workspaceCase{
		id: "fails-in-workspace", mode: "breaks-tests", goal: "Add a second yearly plan",
		outcome: OutcomeRejected, edit: func(task *Task) { task.MaxAttempts = 1 },
	})
	if failed := failedGates(record); !strings.Contains(failed, "tests pass in a clean copy") {
		t.Fatalf("failed on %q", failed)
	}
	refs := f.git(
		f.source,
		"for-each-ref",
		"--format=%(refname)",
		"refs/devsy/goals/fails-in-workspace",
	)
	if refs != "refs/devsy/goals/fails-in-workspace/evidence" {
		t.Fatalf("refs = %q, want only the evidence", refs)
	}
	record = f.inWorkspace(inside, workspaceCase{
		id: "planned-in-workspace", mode: modeGood, outcome: OutcomeDelivered,
		planner: "STANDIN_PLAN=second sh " + toolsDir + "/standin-planner.sh",
	})
	report := f.git(f.source, "show", record.EvidenceRef+":baseline/plan.json")
	if !strings.Contains(report, "two-yearly-plans") {
		t.Fatalf("the evidence ref holds no plan: %s", report)
	}
	f.inWorkspace(outside, workspaceCase{
		id: "agents-on-host", mode: modeGood, outcome: OutcomeDelivered, edit: hostAgents,
		planner: "test -n \"$DEVSY_TASK\" && STANDIN_PLAN=second sh " + planner,
	})
	f.inWorkspace(outside, workspaceCase{
		id: "planner-edits-project", mode: modeGood, outcome: OutcomeNeedsPerson, edit: hostAgents,
		planner: "echo changed >> src/index.html; STANDIN_PLAN=second sh " + planner,
	})
}

func TestLimitedAgentsAreRefusedWhereTheLimitCannotHold(t *testing.T) {
	base := Task{ID: "limited", Goal: "g", Source: ".", Agent: "true"}
	for name, tc := range map[string]struct {
		edit func(*Task)
		want string
	}{
		"on this machine": {
			func(task *Task) { task.Workspace.AgentsOnHost = true },
			"agents on this machine",
		},
		"held key passed": {
			func(task *Task) { task.PassEnv = []string{"ANTHROPIC_API_KEY"} },
			"already holds that key",
		},
		"unknown key": {
			func(task *Task) { task.Workspace.Keys = []string{"nobody"} },
			"unknown key",
		},
	} {
		task := base
		task.Workspace = &WorkspaceSpec{Keys: []string{"anthropic"}}
		tc.edit(&task)
		if _, err := Normalize(task); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("%s: err = %v, want %q", name, err, tc.want)
		}
	}
}

type plannedCase struct {
	id      string
	mode    string
	plan    string
	planner string
	outcome string
}

func (f *fixture) planned(c plannedCase) *Record {
	f.t.Helper()
	task := f.task(c.id, c.mode)
	task.Checks, task.Pages = nil, nil
	task.Deliver = DeliverBranch
	task.MaxAttempts = 2
	task.Planner, task.PlannerName = "STANDIN_PLAN="+c.plan+" sh "+f.script(
		"standin-planner.sh",
	), c.planner
	record := f.run(task, nil)
	wantOutcome(f.t, record, c.outcome)
	return record
}

func TestPlannerTurnsTheGoalIntoChecks(t *testing.T) {
	f := newFixture(t)
	broken := modeBroken
	own := f.planned(plannedCase{"own-exam", broken, "", standIn, OutcomeNeedsPerson})
	weak := f.planned(plannedCase{"weak-plan", broken, "weak", plannerAgent, OutcomeNeedsPerson})
	impossible := f.planned(
		plannedCase{"impossible-plan", modeGood, "impossible", plannerAgent, OutcomeNeedsPerson},
	)
	f.planned(plannedCase{"mixed-plan", broken, "mixed", plannerAgent, OutcomeDelivered})
	planned := f.planned(plannedCase{"planned", broken, "", plannerAgent, OutcomeDelivered})
	alreadyPasses := `already passes before any change (for example "pricing-page-loads")`
	f.all(
		held{strings.Contains(own.Reason, "writing its own exam"), "reason = " + own.Reason},
		held{
			strings.Contains(weak.Reason, alreadyPasses) && weak.Attempts == 0,
			"reason = " + weak.Reason,
		},
		held{
			strings.Contains(impossible.Reason, "the check itself may be wrong") &&
				impossible.Attempts == 2,
			"reason = " + impossible.Reason,
		},
		held{planned.Attempts == 2, "want the broken first attempt caught by the planner's pages"},
	)
	if _, err := os.Stat(filepath.Join(planned.EvidenceDir, "baseline", "plan.json")); err != nil {
		t.Fatal(err)
	}
}

func TestProjectWithNothingToDeployIsJudgedByItsTests(t *testing.T) {
	f := newFixture(t)
	f.change("library contract", func(dir string) {
		contract := `{"test": "sh test.sh", "protected": ["test.sh"]}` + "\n"
		f.write(filepath.Join(dir, filepath.FromSlash(contractFile)), contract)
	})
	task := f.task("library", modeGood)
	task.Pages = nil
	task.Checks = []Check{
		{Name: "yearly-in-source", Run: "grep -q '90 a year' src/pricing.html", Stage: StageTest},
	}
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
	if f.main() != record.Commit || record.Deployment != nil || f.live() != "" {
		t.Fatalf("main %s commit %s deployment %+v", f.main(), record.Commit, record.Deployment)
	}
	live := f.task("library-live", modeGood)
	live.Pages = nil
	record = f.run(live, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "needs a running version") {
		t.Fatalf("reason = %q", record.Reason)
	}
}

func TestRunKilledWhileReleasingIsNotQuietlyRepeated(t *testing.T) {
	f := newFixture(t)
	task := f.task("killed", modeGood)
	died := errors.New("the machine went away")
	_, err := Run(context.Background(), task, Options{
		StateDir: f.state, beforeRelease: func() error { return died },
	})
	if !errors.Is(err, died) {
		t.Fatalf("err = %v", err)
	}
	f.write(journalPath(f.state, task.ID), `{"base":"main","commit":"abc","release":"killed-abc"}`)
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "was stopped while it was releasing killed-abc") {
		t.Fatalf("reason = %q", record.Reason)
	}
	record, err = Run(context.Background(), task, Options{StateDir: f.state, Fresh: true})
	if err != nil {
		t.Fatal(err)
	}
	wantOutcome(t, record, OutcomeDelivered)
}

func TestProjectRulesSendSomeChangesToAPerson(t *testing.T) {
	f := newFixture(t)
	f.change("project rules", func(dir string) {
		f.replace(
			filepath.Join(dir, filepath.FromSlash(contractFile)),
			`"build"`, `"askBefore": ["src/style.css"], "maxChangedLines": 3, "build"`,
		)
	})
	before := f.main()
	styled := f.task("styled", "always-broken")
	record := f.run(styled, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "wants a person to approve: src/style.css") ||
		f.main() != before {
		t.Fatalf("reason = %q", record.Reason)
	}
	styled.Answer = "approve src/style.css"
	record = f.run(styled, nil)
	wantOutcome(t, record, OutcomeRejected)
	if failed := failedGates(record); !strings.Contains(
		failed,
		"page looks the same as before",
	) {
		t.Fatalf("an approved file skipped the other checks: %q", failed)
	}
	wantOutcome(t, f.run(f.task("small", modeGood), nil), OutcomeDelivered)
	large := f.task("large", modeGood)
	large.Goal = "Add a second yearly plan with a link to its terms"
	large.Checks = []Check{
		{Name: "terms-linked", Run: `curl -fsS "$DEVSY_URL/pricing.html" | grep -q yearly-terms`},
	}
	large.Agent = strings.Replace(large.Agent, "STANDIN_MODE=good", "STANDIN_MODE=large", 1)
	record = f.run(large, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "more than the 3 this project lets through") {
		t.Fatalf("reason = %q", record.Reason)
	}
}

func TestChangeEndingInBlankLinesOrWithoutANewlineIsCarriedOverExactly(t *testing.T) {
	f := newFixture(t)
	task := f.task("blank-edges", "blank-edges")
	task.Deliver = DeliverBranch
	task.Pages = []string{"/pricing.html", "/about.html"}
	task.MaxAttempts = 1
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
	raw := func(file string) string {
		out, err := gitRaw(
			context.Background(),
			f.source,
			nil,
			"cat-file",
			"-p",
			record.Commit+":"+file,
		)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	if got := raw("src/extra.css"); got != "body { margin: 0; }" {
		t.Fatalf("extra.css = %q", got)
	}
	if got := raw("src/about.html"); !strings.HasSuffix(got, "\n<p>trailing</p>\n\n \n") {
		t.Fatalf("about.html ends in %q", got[max(len(got)-40, 0):])
	}
}

func TestTitleOfAnotherPageMayNotChange(t *testing.T) {
	f := newFixture(t)
	task := f.task("titles", "titles")
	task.Deliver = DeliverBranch
	task.MaxAttempts = 1
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeRejected)
	if !strings.Contains(record.Reason, "text of /about.html") {
		t.Fatalf("reason = %q", record.Reason)
	}
}

func TestPageText(t *testing.T) {
	got := pageText(
		"<html><head><title>A &amp; B</title><style>p{}</style></head>" +
			"<body><!-- x --><p>One\n two</p><script>var a = 1</script></body></html>",
	)
	if got != "A & B One two" {
		t.Fatalf("pageText = %q", got)
	}
	if diff := firstDifference("a b c d", "a b x d"); !strings.Contains(diff, "now \"a b x d\"") {
		t.Fatalf("firstDifference = %q", diff)
	}
}

func TestChangeFarDownAPageCountsAsAVisibleChange(t *testing.T) {
	f := newFixture(t)
	f.change("tall pictures", func(dir string) {
		f.replace(
			filepath.Join(dir, filepath.FromSlash(contractFile)),
			`"viewports": ["390x844"]`, `"viewports": ["390x844", "390x4000"]`,
		)
	})
	task := f.task("far-down", "far-down")
	task.Deliver = DeliverBranch
	task.MaxAttempts = 1
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
}

func TestChangedLinesCountsOnlyHunkLines(t *testing.T) {
	patch := "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1,2 +1,2 @@\n same\n---old\n+++new\n"
	if got := changedLines(patch); got != 2 {
		t.Fatalf("changed lines = %d, want 2", got)
	}
}

func TestLinksAreReadFromAnyHTMLAttributeForm(t *testing.T) {
	here, err := url.Parse("http://site.test/docs/")
	if err != nil {
		t.Fatal(err)
	}
	body := `<a href=/missing.html>a</a><img src="pic.png"><a data-x="href='/no'" href='/b#top'>b</a>`
	got := strings.Join(linksOn(here, body, "http://site.test"), " ")
	want := "http://site.test/missing.html http://site.test/docs/pic.png http://site.test/b"
	if got != want {
		t.Fatalf("links = %q, want %q", got, want)
	}
	if text := pageText(`<div data-note="x > old">Same</div>`); text != "Same" {
		t.Fatalf("text = %q", text)
	}
}

func TestCrawlFollowsPagesWithoutAnExtensionAndSaysWhenItStopsEarly(t *testing.T) {
	mux := http.NewServeMux()
	page := func(body string) http.HandlerFunc {
		return func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(body))
		}
	}
	var many strings.Builder
	for i := range crawlLimit + 5 {
		fmt.Fprintf(&many, `<a href="/n/%d">n</a>`, i)
	}
	mux.HandleFunc("/{$}", page(`<a href="/about">about</a>`))
	mux.HandleFunc("/about", page(`<a href="/missing.html">gone</a>`))
	mux.HandleFunc("/many", page(many.String()))
	mux.HandleFunc("/n/", page("ok"))
	server := httptest.NewServer(mux)
	defer server.Close()
	_, broken := crawl(context.Background(), server.URL, nil)
	if len(broken) != 1 || !strings.Contains(broken[0], "/missing.html") {
		t.Fatalf("broken = %v, want the link found on /about", broken)
	}
	_, broken = crawl(context.Background(), server.URL, []string{"/many"})
	if !slices.ContainsFunc(
		broken,
		func(line string) bool { return strings.Contains(line, "were not checked") },
	) {
		t.Fatalf("broken = %v, want a note that the crawl stopped early", broken)
	}
}

func TestTaskNamesAndChecksAreValidated(t *testing.T) {
	f := newFixture(t)
	for _, id := range []string{"target", "a.lock", "b.json"} {
		task := f.task(id, modeGood)
		if _, err := Normalize(task); err == nil {
			t.Fatalf("the id %s was accepted", id)
		}
	}
	named := f.task("host-agent", modeGood)
	named.AgentName = CheckerHost
	if _, err := Normalize(named); err == nil {
		t.Fatal("an agent named like Devsy's own checker was accepted")
	}
	staged := f.task("bad-stage", modeGood)
	staged.Checks = []Check{{Name: "yearly", Run: "false", Stage: "tests"}}
	record := f.run(staged, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	twice := f.task("same-name", modeGood)
	twice.Checks = []Check{{Name: "home-has-headline", Run: goalCheck}}
	record = f.run(twice, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "two checks are named") {
		t.Fatalf("reason = %q", record.Reason)
	}
}

func TestNamedPageOutsideTheContractMustStillChange(t *testing.T) {
	f := newFixture(t)
	f.change("fewer contract pages", func(dir string) {
		f.replace(
			filepath.Join(dir, filepath.FromSlash(contractFile)),
			`"pages": ["/index.html", "/pricing.html", "/about.html"]`, `"pages": ["/index.html"]`,
		)
	})
	task := f.task("about-only", modeGood)
	task.Checks = nil
	task.Pages = []string{"/about.html"}
	task.MaxAttempts = 1
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeRejected)
	if failed := failedGates(record); !strings.Contains(
		failed,
		"page changed as the goal says: /about.html",
	) {
		t.Fatalf("failed on %q", failed)
	}
}

func TestCommandsStopWithTheirChildrenAndPassCancellationOn(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	res, err := runShell(context.Background(), command{
		dir: t.TempDir(), timeout: 200 * time.Millisecond,
		run: "(sleep 2; echo late > " + marker + ") & wait",
	})
	if err != nil || res.Exit != -1 {
		t.Fatalf("timed out command gave %+v, %v", res, err)
	}
	time.Sleep(2500 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a child of the timed out command kept running")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := runShell(
		ctx,
		command{dir: t.TempDir(), run: "true", timeout: time.Second},
	); err == nil {
		t.Fatal("a cancelled run was reported as a failed command")
	}
}

func TestTestFilesNamedByTheContractAreProtectedAndCheckedFilesStayPut(t *testing.T) {
	f := newFixture(t)
	contract := func(dir string) string { return filepath.Join(dir, filepath.FromSlash(contractFile)) }
	f.change("nothing listed as protected", func(dir string) {
		f.replace(contract(dir), `"protected": ["build.sh", "test.sh"]`, `"protected": []`)
	})
	record := f.run(f.task("swaps-tests", "edits-tests"), nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "test.sh") {
		t.Fatalf("reason = %q", record.Reason)
	}
	f.change("tests that edit the project", func(dir string) {
		f.replace(
			contract(dir),
			`"test": "sh test.sh"`,
			`"test": "sh test.sh && echo true >> build.sh"`,
		)
	})
	record = f.run(f.task("tests-edit", modeGood), nil)
	wantOutcome(t, record, OutcomeRejected)
	if failed := failedGates(record); !strings.Contains(failed, "still the delivered commit") {
		t.Fatalf("failed on %q", failed)
	}
}

func TestLinksFollowTheDocumentBase(t *testing.T) {
	here, err := url.Parse("http://site.test/")
	if err != nil {
		t.Fatal(err)
	}
	got := linksOn(here, `<base href="/docs/"><a href="topic">Topic</a>`, "http://site.test")
	if !slices.Contains(got, "http://site.test/docs/topic") {
		t.Fatalf("links = %v", got)
	}
}

func TestRunStopsAtItsCostLimit(t *testing.T) {
	f := newFixture(t)
	task := f.task("costly", "always-broken")
	task.Agent = "STANDIN_COST=0.40 " + task.Agent
	task.MaxAttempts = 3
	task.MaxCostUSD = 0.5
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if record.Attempts != 2 || record.Spent.USD < 0.79 ||
		!strings.Contains(record.Reason, "limit for this run is $0.50") {
		t.Fatalf("attempts %d, spent %+v, reason %q", record.Attempts, record.Spent, record.Reason)
	}
}

func TestRunStopsAtItsTimeLimit(t *testing.T) {
	l := &loop{
		task:     Task{MaxMinutes: 30},
		contract: Contract{MaxMinutes: 5},
		record:   &Record{StartedAt: time.Now().Add(-10 * time.Minute)},
	}
	l.setLimits()
	stopped, isStop := errors.AsType[*stop](l.withinLimits())
	if !isStop || stopped.outcome != OutcomeNeedsPerson || l.record.Spent.LimitMinute != 5 {
		t.Fatalf("limits = %+v, stop = %+v", l.record.Spent, stopped)
	}
	l.record.StartedAt = time.Now()
	if err := l.withinLimits(); err != nil || l.agentTime() > 5*time.Minute {
		t.Fatalf("a fresh run was stopped (%v) or its agent may run %s", err, l.agentTime())
	}
}
