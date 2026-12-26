package goal

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goalCheck = `curl -fsS "$DEVSY_URL/pricing.html" | grep -q '90 a year'`

type fixture struct {
	t      *testing.T
	root   string
	source string
	state  string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	if _, err := findBrowser(); err != nil {
		t.Skip(err)
	}
	root := t.TempDir()
	seed := filepath.Join(root, "seed")
	site, err := filepath.Abs(filepath.Join("testdata", "site"))
	if err != nil {
		t.Fatal(err)
	}
	if err := copyTree(site, seed); err != nil {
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
	return Task{
		ID: id, Goal: "Show a yearly price of $90 a year on the pricing page",
		Source: f.source, Base: "main", Deliver: DeliverMerge, MaxAttempts: 2,
		Checks:    []Check{{Name: "yearly-price-shown", Run: goalCheck}},
		Pages:     []string{"/pricing.html"},
		Agent:     "STANDIN_MODE=" + mode + " STANDIN_SOURCE=" + f.source + " sh " + script,
		AgentName: "stand-in",
	}
}

func (f *fixture) run(task Task, wrap func(Target) Target) *Record {
	f.t.Helper()
	record, err := Run(context.Background(), task, Options{StateDir: f.state, Wrap: wrap})
	if err != nil {
		f.t.Fatal(err)
	}
	if problems, err := Verify(record.EvidenceDir); err != nil || len(problems) > 0 {
		f.t.Fatalf("record does not match its evidence: %v %v", problems, err)
	}
	return record
}

func (f *fixture) main() string { return f.git(f.source, "rev-parse", "main") }

func (f *fixture) live() string {
	link, err := os.Readlink(filepath.Join(f.state, "target", "live"))
	if err != nil {
		return ""
	}
	return link
}

func failedGates(record *Record, attempt int) string {
	var names []string
	for _, gate := range record.Gates {
		if gate.Attempt == attempt && !gate.Passed {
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
	record := f.run(f.task("yearly", "broken-then-fixed"), nil)
	wantOutcome(t, record, OutcomeDelivered)
	if record.Attempts != 2 {
		t.Fatalf("attempts = %d, want 2", record.Attempts)
	}
	failed := failedGates(record, 1)
	if !strings.Contains(failed, "page looks the same as before: /about.html") {
		t.Fatalf("attempt 1 failed on %q, want the about page picture", failed)
	}
	if f.main() == before || f.main() != record.Commit {
		t.Fatalf("main = %s, want the delivered commit %s", f.main(), record.Commit)
	}
	if !strings.HasSuffix(f.live(), record.Commit[:10]) {
		t.Fatalf("live = %q, want the release of %s", f.live(), record.Commit)
	}
	feedback, err := os.ReadFile(filepath.Join(record.EvidenceDir, "attempt-1", "feedback.txt"))
	if err != nil || !strings.Contains(string(feedback), "/about.html was not part of the goal") {
		t.Fatalf("feedback = %q, %v", feedback, err)
	}
	if parent := f.git(f.source, "rev-parse", record.EvidenceRef+"^"); parent != record.Commit {
		t.Fatalf("the evidence commit sits on %s, want the delivered commit", parent)
	}
	if shown := f.git(
		f.source,
		"show",
		record.EvidenceRef+":record.json",
	); !strings.Contains(
		shown,
		`"outcome": "delivered"`,
	) {
		t.Fatal("the evidence ref does not hold the record")
	}
	for _, name := range []string{"report.html", "attempt-2/pictures/pricing.html.390x844.diff.png", "attempt-2/change.patch"} {
		if _, err := os.Stat(filepath.Join(record.EvidenceDir, name)); err != nil {
			t.Fatal(err)
		}
	}
	again := f.run(f.task("yearly", "always-broken"), nil)
	if again.Commit != record.Commit || again.Outcome != OutcomeDelivered {
		t.Fatal("a rerun on the same base did not return the saved record")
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
			if failed := failedGates(record, 2); !strings.Contains(failed, gate) {
				t.Fatalf("attempt 2 failed on %q, want %q", failed, gate)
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
	wantOutcome(t, f.run(f.task("first", "good"), nil), OutcomeDelivered)
	record := f.run(f.task("second", "good"), nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "already passes before any change") ||
		record.Attempts != 0 {
		t.Fatalf("reason = %q, attempts = %d", record.Reason, record.Attempts)
	}
	task := f.task("third", "good")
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
	record := f.run(f.task("on-broken-base", "good"), nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "already has broken links") || record.Attempts != 0 {
		t.Fatalf("reason = %q", record.Reason)
	}
}

func TestPageThatNeverLooksTheSameIsNotCompared(t *testing.T) {
	f := newFixture(t)
	f.change("add noise", func(dir string) {
		page := filepath.Join(dir, "src", "about.html")
		raw, err := os.ReadFile(page)
		if err != nil {
			t.Fatal(err)
		}
		noisy := strings.Replace(
			string(raw),
			"</main>",
			`<script>document.write('<div style="height:'+(100+Math.random()*900)+'px;background:#c33"></div>')</script></main>`,
			1,
		)
		if err := os.WriteFile(page, []byte(noisy), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	record := f.run(f.task("noisy", "good"), nil)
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
	task := f.task("branch-only", "good")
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
	if failed := failedGates(rejected, 2); !strings.Contains(failed, "allowed paths") {
		t.Fatalf("failed on %q", failed)
	}
}

func TestReviewerMustBeSomeoneElse(t *testing.T) {
	f := newFixture(t)
	reviewer, err := filepath.Abs(filepath.Join("testdata", "standin-reviewer.sh"))
	if err != nil {
		t.Fatal(err)
	}
	task := f.task("self-review", "good")
	task.Reviewer, task.ReviewerName = "sh "+reviewer, "stand-in"
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if record.Attempts != 0 {
		t.Fatal("the run started although the reviewer is the writer")
	}
	task = f.task("reviewed", "good")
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
		if err := os.WriteFile(page, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	first := f.task("contact-kept", "good")
	first.Goal = "Keep the site as it is, released once"
	first.Checks = []Check{{Name: "yearly-price-shown", Run: goalCheck}}
	wantOutcome(t, f.run(first, nil), OutcomeDelivered)
	liveBefore, mainBefore := f.live(), f.main()

	oldSite := t.TempDir()
	seedDist := filepath.Join(f.root, "seed", "src")
	if err := copyTree(seedDist, oldSite); err != nil {
		t.Fatal(err)
	}
	stale := httptest.NewServer(liveHandler(oldSite))
	defer stale.Close()

	second := f.task("monthly-heading", "good")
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
	if !strings.Contains(record.Reason, "failed on the live site, so it was rolled back") {
		t.Fatalf("reason = %q", record.Reason)
	}
	if f.live() != liveBefore || f.main() != mainBefore {
		t.Fatalf("live %q main %s, want %q and %s", f.live(), f.main(), liveBefore, mainBefore)
	}
	if record.Deployment == nil || !record.Deployment.RolledBack || record.Deployment.Promoted {
		t.Fatalf("deployment = %+v", record.Deployment)
	}
}

func TestProjectDeployCommandsReplaceTheLocalTarget(t *testing.T) {
	f := newFixture(t)
	hosting := t.TempDir()
	server := httptest.NewServer(liveHandler(hosting))
	defer server.Close()
	f.change("deploy with commands", func(dir string) {
		path := filepath.Join(dir, ".devsy", "delivery.json")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		deploy := `"deploy": {
    "preview": "rm -rf ` + hosting + `/$DEVSY_RELEASE && cp -r $DEVSY_RELEASE_DIR ` + hosting + `/$DEVSY_RELEASE && echo ` + server.URL + `/$DEVSY_RELEASE",
    "promote": "(readlink ` + hosting + `/live || true) > ` + hosting + `/previous; ln -sfn $DEVSY_RELEASE ` + hosting + `/live && echo ` + server.URL + `/live",
    "rollback": "ln -sfn $(cat ` + hosting + `/previous) ` + hosting + `/live",
    "remove": "test \"$(readlink ` + hosting + `/live)\" = $DEVSY_RELEASE || rm -rf ` + hosting + `/$DEVSY_RELEASE"
  },
  "build"`
		edited := strings.Replace(string(raw), `"build"`, deploy, 1)
		if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
			t.Fatal(err)
		}
	})
	record := f.run(f.task("by-command", "broken-then-fixed"), nil)
	wantOutcome(t, record, OutcomeDelivered)
	link, err := os.Readlink(filepath.Join(hosting, "live"))
	if err != nil || !strings.HasSuffix(link, record.Commit[:10]) {
		t.Fatalf("live = %q, %v", link, err)
	}
	entries, _ := os.ReadDir(hosting)
	if len(entries) != 3 {
		t.Fatalf("hosting holds %d entries, want live, previous and one release", len(entries))
	}
}

func TestEditedEvidenceIsNoticed(t *testing.T) {
	f := newFixture(t)
	record := f.run(f.task("tamper", "good"), nil)
	wantOutcome(t, record, OutcomeDelivered)
	log := filepath.Join(record.EvidenceDir, "attempt-1", "test.log")
	if err := os.WriteFile(log, []byte("all good, trust me\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	problems, err := Verify(record.EvidenceDir)
	if err != nil || len(problems) != 1 ||
		!strings.Contains(problems[0], "was changed after the check") {
		t.Fatalf("problems = %v, %v", problems, err)
	}
}

func TestTaskFileIsCheckedBeforeAnythingRuns(t *testing.T) {
	f := newFixture(t)
	task := f.task("Bad Id", "good")
	if _, err := Run(context.Background(), task, Options{StateDir: f.state}); err == nil {
		t.Fatal("a task id with capitals and spaces was accepted")
	}
	task = f.task("no-agent", "good")
	task.Agent, task.AgentName = "", ""
	if _, err := Run(context.Background(), task, Options{StateDir: f.state}); err == nil {
		t.Fatal("a task without an agent was accepted")
	}
	raw, err := json.Marshal(f.task("from-file", "good"))
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(f.root, "task.json")
	if err := os.WriteFile(file, raw, 0o644); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadTask(file)
	if err != nil || loaded.ID != "from-file" {
		t.Fatalf("loaded = %+v, %v", loaded, err)
	}
}

func TestAgentRunsInADevsyWorkspace(t *testing.T) {
	devsy := os.Getenv("GOALLOOP_DEVSY")
	if devsy == "" {
		t.Skip("set GOALLOOP_DEVSY to a devsy binary with `devsy agent` and a Docker provider")
	}
	script, err := filepath.Abs(filepath.Join("testdata", "standin-agent.sh"))
	if err != nil {
		t.Fatal(err)
	}
	f := newFixture(t)
	task := f.task("in-workspace", "broken-then-fixed")
	task.Agent = "STANDIN_MODE=broken-then-fixed sh " + toolsDir + "/standin-agent.sh"
	task.Workspace = &WorkspaceSpec{
		Devsy:         devsy,
		FallbackImage: "mcr.microsoft.com/devcontainers/base:alpine",
		Tools:         []string{script},
	}
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
	if record.Attempts != 2 || f.main() != record.Commit {
		t.Fatalf("attempts = %d, main = %s, commit = %s", record.Attempts, f.main(), record.Commit)
	}
	asking := f.task("asks-in-workspace", "ask")
	asking.Goal = "Add a second yearly plan"
	asking.Checks = []Check{
		{
			Name: "two-yearly-plans",
			Run:  `test "$(curl -fsS "$DEVSY_URL/pricing.html" | grep -c '90 a year')" = 2`,
		},
	}
	asking.Agent = "STANDIN_MODE=ask sh " + toolsDir + "/standin-agent.sh"
	asking.Workspace = task.Workspace
	record = f.run(asking, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Question, "$90 or $99") {
		t.Fatalf("question = %q", record.Question)
	}
	failing := f.task("fails-in-workspace", "breaks-tests")
	failing.Goal = "Add a second yearly plan"
	failing.Checks = asking.Checks
	failing.MaxAttempts = 1
	failing.Agent = "STANDIN_MODE=breaks-tests sh " + toolsDir + "/standin-agent.sh"
	failing.Workspace = task.Workspace
	record = f.run(failing, nil)
	wantOutcome(t, record, OutcomeRejected)
	if failed := failedGates(record, 1); !strings.Contains(failed, "tests pass in a clean copy") {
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
	planner, err := filepath.Abs(filepath.Join("testdata", "standin-planner.sh"))
	if err != nil {
		t.Fatal(err)
	}
	planned := f.task("planned-in-workspace", "good")
	planned.Goal = "Add a second yearly plan, planned by another agent"
	planned.Checks, planned.Pages = nil, nil
	planned.Deliver = DeliverBranch
	planned.Agent = "STANDIN_MODE=good sh " + toolsDir + "/standin-agent.sh"
	planned.Planner, planned.PlannerName = "STANDIN_PLAN=second sh "+toolsDir+"/standin-planner.sh", "planner-agent"
	planned.Workspace = &WorkspaceSpec{
		Devsy:         devsy,
		FallbackImage: task.Workspace.FallbackImage,
		Tools:         []string{script, planner},
	}
	record = f.run(planned, nil)
	wantOutcome(t, record, OutcomeDelivered)
	report := f.git(f.source, "show", record.EvidenceRef+":baseline/plan.json")
	if !strings.Contains(report, "two-yearly-plans") {
		t.Fatalf("the evidence ref holds no plan: %s", report)
	}

	onHost := f.task("agents-on-host", "good")
	onHost.Goal = "Add a second yearly plan, with the agents on this machine and the builds in workspaces"
	onHost.Checks, onHost.Pages = nil, nil
	onHost.Deliver = DeliverBranch
	onHost.Agent = "test -n \"$DEVSY_TASK\" && STANDIN_MODE=good sh " + script
	onHost.Planner, onHost.PlannerName = "test -n \"$DEVSY_TASK\" && STANDIN_PLAN=second sh "+planner, "planner-agent"
	onHost.Workspace = &WorkspaceSpec{
		Devsy:         devsy,
		FallbackImage: task.Workspace.FallbackImage,
		AgentsOnHost:  true,
	}
	record = f.run(onHost, nil)
	wantOutcome(t, record, OutcomeDelivered)

	meddling := onHost
	meddling.ID = "planner-edits-project"
	meddling.Planner = "echo changed >> src/index.html; STANDIN_PLAN=second sh " + planner
	record = f.run(meddling, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
}

func TestPlannerTurnsTheGoalIntoChecks(t *testing.T) {
	f := newFixture(t)
	planner, err := filepath.Abs(filepath.Join("testdata", "standin-planner.sh"))
	if err != nil {
		t.Fatal(err)
	}
	bare := func(id string) Task {
		task := f.task(id, "broken-then-fixed")
		task.Checks, task.Pages = nil, nil
		task.Deliver = DeliverBranch
		return task
	}
	own := bare("own-exam")
	own.Planner, own.PlannerName = "sh "+planner, "stand-in"
	record := f.run(own, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "writing its own exam") {
		t.Fatalf("reason = %q", record.Reason)
	}
	weak := bare("weak-plan")
	weak.Planner, weak.PlannerName = "STANDIN_PLAN=weak sh "+planner, "planner-agent"
	record = f.run(weak, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(
		record.Reason,
		`already passes before any change (for example "pricing-page-loads")`,
	) ||
		record.Attempts != 0 {
		t.Fatalf("reason = %q", record.Reason)
	}
	impossible := bare("impossible-plan")
	impossible.Agent = strings.Replace(impossible.Agent, "broken-then-fixed", "good", 1)
	impossible.Planner, impossible.PlannerName = "STANDIN_PLAN=impossible sh "+planner, "planner-agent"
	record = f.run(impossible, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "the check itself may be wrong") || record.Attempts != 2 {
		t.Fatalf("reason = %q, attempts = %d", record.Reason, record.Attempts)
	}
	mixed := bare("mixed-plan")
	mixed.Planner, mixed.PlannerName = "STANDIN_PLAN=mixed sh "+planner, "planner-agent"
	record = f.run(mixed, nil)
	wantOutcome(t, record, OutcomeDelivered)
	planned := bare("planned")
	planned.Planner, planned.PlannerName = "sh "+planner, "planner-agent"
	record = f.run(planned, nil)
	wantOutcome(t, record, OutcomeDelivered)
	if record.Attempts != 2 {
		t.Fatalf(
			"attempts = %d, want the broken first attempt caught by the planner's pages",
			record.Attempts,
		)
	}
	if _, err := os.Stat(filepath.Join(record.EvidenceDir, "baseline", "plan.json")); err != nil {
		t.Fatal(err)
	}
}

func TestProjectWithNothingToDeployIsJudgedByItsTests(t *testing.T) {
	f := newFixture(t)
	f.change("library contract", func(dir string) {
		contract := `{"test": "sh test.sh", "protected": ["test.sh"]}` + "\n"
		if err := os.WriteFile(
			filepath.Join(dir, ".devsy", "delivery.json"),
			[]byte(contract),
			0o644,
		); err != nil {
			t.Fatal(err)
		}
	})
	task := f.task("library", "good")
	task.Pages = nil
	task.Checks = []Check{
		{Name: "yearly-in-source", Run: "grep -q '90 a year' src/pricing.html", Stage: StageTest},
	}
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
	if f.main() != record.Commit || record.Deployment != nil || f.live() != "" {
		t.Fatalf("main %s commit %s deployment %+v", f.main(), record.Commit, record.Deployment)
	}
	live := f.task("library-live", "good")
	live.Pages = nil
	record = f.run(live, nil)
	wantOutcome(t, record, OutcomeNeedsPerson)
	if !strings.Contains(record.Reason, "needs a running version") {
		t.Fatalf("reason = %q", record.Reason)
	}
}

func TestRunKilledWhileReleasingIsNotQuietlyRepeated(t *testing.T) {
	f := newFixture(t)
	task := f.task("killed", "good")
	died := errors.New("the machine went away")
	_, err := Run(context.Background(), task, Options{
		StateDir: f.state, beforeRelease: func() error { return died },
	})
	if !errors.Is(err, died) {
		t.Fatalf("err = %v", err)
	}
	if err := os.WriteFile(
		journalPath(f.state, task.ID),
		[]byte(`{"base":"main","commit":"abc","release":"killed-abc"}`),
		0o644,
	); err != nil {
		t.Fatal(err)
	}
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
		path := filepath.Join(dir, ".devsy", "delivery.json")
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		edited := strings.Replace(
			string(raw),
			`"build"`,
			`"askBefore": ["src/style.css"], "maxChangedLines": 3, "build"`,
			1,
		)
		if err := os.WriteFile(path, []byte(edited), 0o644); err != nil {
			t.Fatal(err)
		}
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
	if failed := failedGates(
		record,
		2,
	); !strings.Contains(
		failed,
		"page looks the same as before",
	) {
		t.Fatalf("an approved file skipped the other checks: %q", failed)
	}
	wantOutcome(t, f.run(f.task("small", "good"), nil), OutcomeDelivered)
	large := f.task("large", "good")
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
	if got := f.git(
		f.source,
		"show",
		record.Commit+":src/extra.css",
	); got != "body { margin: 0; }" {
		t.Fatalf("extra.css = %q", got)
	}
	about, err := gitEnv(
		context.Background(),
		f.source,
		nil,
		"cat-file",
		"-p",
		record.Commit+":src/about.html",
	)
	if err != nil || !strings.Contains(about, "<p>trailing</p>") {
		t.Fatalf("about.html = %q, %v", about, err)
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
		"<html><head><title>A &amp; B</title><style>p{}</style></head><body><!-- x --><p>One\n two</p><script>var a = 1</script></body></html>",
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
	task := f.task("far-down", "far-down")
	task.Deliver = DeliverBranch
	task.MaxAttempts = 1
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
}
