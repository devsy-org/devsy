package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	agentAskExit   = 10
	agentTimeout   = 30 * time.Minute
	commandTimeout = 10 * time.Minute
	checkTimeout   = 2 * time.Minute
	maxNoise       = 0.02
)

type stop struct {
	outcome  string
	reason   string
	question string
}

func (s *stop) Error() string { return s.reason }

func ask(reason, question string) error {
	return &stop{outcome: OutcomeNeedsPerson, reason: reason, question: question}
}

type loop struct {
	task          Task
	contract      Contract
	stateDir      string
	dir           string
	work          string
	target        Target
	targetAt      string
	record        *Record
	progress      io.Writer
	browser       string
	checks        []Check
	baseDir       string
	baseURL       string
	noise         map[string]float64
	baseText      map[string]string
	planned       map[string]bool
	workspaces    map[string]string
	beforeRelease func() error
	wrap          func(Target) Target
}

func (l *loop) evidence(paths ...string) []Evidence {
	var out []Evidence
	for _, path := range paths {
		sum, err := hashFile(path)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(l.dir, path)
		if err != nil {
			rel = path
		}
		out = append(out, Evidence{Path: rel, SHA256: sum})
	}
	return out
}

func (l *loop) gate(attempt int, name, checker string, passed bool, detail string, files ...string) bool {
	gate := Gate{
		Attempt: attempt, Name: name, Checker: checker, Passed: passed,
		Detail: detail, Evidence: l.evidence(files...),
	}
	l.record.Gates = append(l.record.Gates, gate)
	mark := "pass"
	if !passed {
		mark = "FAIL"
	}
	where := "baseline"
	if attempt > 0 {
		where = fmt.Sprintf("attempt %d", attempt)
	}
	fmt.Fprintf(l.progress, "[%s] %s  %s (checked by %s) %s\n", where, mark, name, checker, detail)
	return passed
}

func loadContract(ctx context.Context, source, commit string) (Contract, error) {
	var contract Contract
	raw, err := git(ctx, source, "show", commit+":.devsy/delivery.json")
	if err != nil {
		return contract, ask(
			"the base commit has no .devsy/delivery.json, so nothing says how to build, deploy or check this project",
			"Add .devsy/delivery.json to the project (build, output, test, checks, pages)?",
		)
	}
	if err := json.Unmarshal([]byte(raw), &contract); err != nil {
		return contract, fmt.Errorf("read .devsy/delivery.json: %w", err)
	}
	if (contract.Build == "") != (contract.Output == "") {
		return contract, errors.New(".devsy/delivery.json needs build and output together, or neither for a project with nothing to deploy")
	}
	if contract.Build == "" && contract.Test == "" {
		return contract, errors.New(".devsy/delivery.json needs a test command when there is nothing to deploy")
	}
	contract.Protected = append(contract.Protected, ".devsy/")
	return contract, nil
}

func (l *loop) mergeChecks() {
	for _, check := range l.contract.Checks {
		if check.Kind == "" {
			check.Kind = KindGuard
		}
		if check.Stage == "" {
			check.Stage = StageLive
		}
		l.checks = append(l.checks, check)
	}
	for _, check := range l.task.Checks {
		if check.Kind == "" {
			check.Kind = KindGoal
		}
		if check.Stage == "" {
			check.Stage = StageLive
		}
		l.checks = append(l.checks, check)
	}
}

func (l *loop) hasGoalCheck() bool {
	for _, check := range l.checks {
		if check.Kind == KindGoal {
			return true
		}
	}
	return false
}

func (l *loop) checkout(ctx context.Context, from, commit, dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if _, err := git(ctx, "", "clone", "-q", "--no-hardlinks", from, dir); err != nil {
		return err
	}
	_, err := git(ctx, dir, "checkout", "-q", "--detach", commit)
	return err
}

func (l *loop) runCheck(ctx context.Context, check Check, dir, address, logPath string) (bool, string, error) {
	env := []string{"DEVSY_URL=" + address, "DEVSY_GOAL=" + l.task.Goal}
	var res result
	var err error
	if check.Stage == StageTest {
		res, err = l.projectShell(ctx, dir, check.Run, logPath, checkTimeout)
	} else {
		res, err = runShell(ctx, l.neutralDir(), env, check.Run, logPath, checkTimeout)
	}
	if err != nil {
		return false, "", err
	}
	return res.Exit == 0, fmt.Sprintf("exit %d", res.Exit), nil
}

func (l *loop) neutralDir() string {
	dir := filepath.Join(l.work, "checks")
	_ = os.MkdirAll(dir, 0o755)
	return dir
}

func (l *loop) build(ctx context.Context, dir, logPath string) (bool, string, error) {
	res, err := l.projectShell(ctx, dir, l.contract.Build, logPath, commandTimeout)
	if err != nil {
		return false, "", err
	}
	if res.Exit != 0 {
		return false, fmt.Sprintf("build exited %d: %s", res.Exit, res.lastLine()), nil
	}
	if _, err := os.Stat(filepath.Join(dir, l.contract.Output)); err != nil {
		return false, "the build left no " + l.contract.Output + " folder", nil
	}
	return true, "", nil
}

func (l *loop) shotPath(attempt int, page, viewport string) string {
	name := strings.Trim(strings.ReplaceAll(page, "/", "_"), "_")
	if name == "" {
		name = "home"
	}
	folder := "baseline"
	if attempt > 0 {
		folder = fmt.Sprintf("attempt-%d", attempt)
	}
	return filepath.Join(l.dir, folder, "pictures", name+"."+viewport+".png")
}

func (l *loop) viewports() []string {
	if len(l.contract.Viewports) > 0 {
		return l.contract.Viewports
	}
	return []string{"1280x1400", "390x844", "1280x6000", "390x8000"}
}

func (l *loop) baseline(ctx context.Context) error {
	l.baseDir = filepath.Join(l.work, "base")
	if err := l.checkout(ctx, l.task.Source, l.record.BaseCommit, l.baseDir); err != nil {
		return err
	}
	logDir := filepath.Join(l.dir, "baseline")
	if l.deploys() {
		buildLog := filepath.Join(logDir, "build.log")
		ok, detail, err := l.build(ctx, l.baseDir, buildLog)
		if err != nil {
			return err
		}
		if !l.gate(0, "base builds", CheckerHost, ok, detail, buildLog) {
			return ask("the base does not build, so a failure could not be blamed on the change", "Fix the base first, or name another base?")
		}
		address, err := l.target.Preview(ctx, l.task.ID+"-base", filepath.Join(l.baseDir, l.contract.Output))
		if err != nil {
			return fmt.Errorf("deploy the base: %w", err)
		}
		l.baseURL = address
	}
	if l.contract.Test != "" {
		testLog := filepath.Join(logDir, "test.log")
		res, err := l.projectShell(ctx, l.baseDir, l.contract.Test, testLog, commandTimeout)
		if err != nil {
			return err
		}
		if !l.gate(0, "base passes its tests", CheckerHost, res.Exit == 0, fmt.Sprintf("exit %d", res.Exit), testLog) {
			return ask("the base already fails its own tests", "Fix the base first, or accept the failing tests as known?")
		}
	}
	return nil
}

func (l *loop) plan(ctx context.Context) error {
	if !l.hasPlanner() {
		return nil
	}
	env := []string{"DEVSY_GOAL=" + l.task.Goal, "DEVSY_URL=" + l.baseURL, "DEVSY_SOURCE_DIR=" + l.baseDir}
	logPath := filepath.Join(l.dir, "baseline", "planner.log")
	var res result
	var err error
	if l.agentsOnHost() {
		res, err = l.planOnHost(ctx, env, logPath)
	} else {
		res, err = l.planInWorkspace(ctx, logPath)
	}
	if err != nil {
		return err
	}
	checker := "planner " + l.task.PlannerName
	var plan Plan
	start := strings.Index(res.Output, "{")
	if res.Exit != 0 || start < 0 || json.Unmarshal([]byte(res.Output[start:]), &plan) != nil {
		l.gate(0, "the goal is turned into checks", checker, false, fmt.Sprintf("exit %d", res.Exit), logPath)
		return ask("the planner could not turn the goal into checks: "+res.lastLine(), "What should be true when this goal is done?")
	}
	raw, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	planPath := filepath.Join(l.dir, "baseline", "plan.json")
	if err := os.WriteFile(planPath, append(raw, '\n'), 0o644); err != nil {
		return err
	}
	l.planned = map[string]bool{}
	for _, check := range plan.Checks {
		l.planned[check.Name] = true
		check.Kind = KindGoal
		if check.Stage == "" {
			check.Stage = StageLive
		}
		l.checks = append(l.checks, check)
	}
	for _, page := range plan.Pages {
		if !contains(l.task.Pages, page) {
			l.task.Pages = append(l.task.Pages, page)
		}
	}
	l.gate(0, "the goal is turned into checks", checker, len(plan.Checks)+len(plan.Pages) > 0,
		fmt.Sprintf("%d checks, %d pages that should change", len(plan.Checks), len(plan.Pages)), planPath, logPath)
	return nil
}

func (l *loop) deploys() bool { return l.contract.Build != "" }

func (l *loop) baselineChecks(ctx context.Context) error {
	address := l.baseURL
	logDir := filepath.Join(l.dir, "baseline")
	if !l.deploys() {
		for _, check := range l.checks {
			if check.Stage == StageLive {
				return ask(
					fmt.Sprintf("the check %q needs a running version, but this project's contract has no build to deploy", check.Name),
					"Mark the check as stage test, or add build and output to .devsy/delivery.json?",
				)
			}
		}
		if len(l.task.Pages) > 0 {
			return ask("the task names pages that should change, but this project has nothing to deploy and photograph",
				"Drop the pages, or add build and output to .devsy/delivery.json?")
		}
	}
	demoted, proving := "", 0
	for index, check := range l.checks {
		logPath := filepath.Join(logDir, "checks", check.Name+".log")
		passed, detail, err := l.runCheck(ctx, check, l.baseDir, address, logPath)
		if err != nil {
			return err
		}
		if check.Kind == KindGoal && passed && l.planned[check.Name] {
			l.checks[index].Kind = KindGuard
			demoted = check.Name
			l.gate(0, "planner's check already holds, kept as a guard: "+check.Name, CheckerHost, true, detail, logPath)
			continue
		}
		if check.Kind == KindGoal {
			proving++
			ok := l.gate(0, "goal check fails before the change: "+check.Name, CheckerHost, !passed, detail, logPath)
			if !ok {
				return ask(
					fmt.Sprintf("the check %q already passes before any change, so it cannot prove the goal was met", check.Name),
					"Is the goal already done, or should the check be stricter?",
				)
			}
			continue
		}
		if !l.gate(0, "guard holds before the change: "+check.Name, CheckerHost, passed, detail, logPath) {
			return ask(
				fmt.Sprintf("the guard %q already fails on the base, so the change could not be judged by it", check.Name),
				"Fix the base first, or drop this guard?",
			)
		}
	}
	if demoted != "" && proving == 0 {
		return ask(
			fmt.Sprintf("every check the planner wrote already passes before any change (for example %q), so nothing can prove the goal was met", demoted),
			"Is the goal already done, or should the checks be stricter?",
		)
	}
	if !l.deploys() {
		return nil
	}
	pages, broken := crawl(ctx, address, l.contract.Pages)
	if !l.gate(0, "links resolve before the change", CheckerHost, len(broken) == 0, linkDetail(pages, broken)) {
		return ask("the base already has broken links: "+strings.Join(broken, ", "), "Fix the base first?")
	}
	var shots []string
	l.noise = map[string]float64{}
	l.baseText = map[string]string{}
	for _, page := range l.contract.Pages {
		if status, body, err := fetch(ctx, address+page); err == nil && status == http.StatusOK {
			if _, again, err := fetch(ctx, address+page); err == nil && pageText(again) == pageText(body) {
				l.baseText[page] = pageText(body)
			}
		}
		for _, viewport := range l.viewports() {
			out := l.shotPath(0, page, viewport)
			if err := photograph(ctx, l.browser, address+page, out, viewport); err != nil {
				return err
			}
			again := strings.TrimSuffix(out, ".png") + ".again.png"
			if err := photograph(ctx, l.browser, address+page, again, viewport); err != nil {
				return err
			}
			diff, err := comparePictures(out, again, strings.TrimSuffix(out, ".png")+".noise.png")
			if err != nil {
				return err
			}
			l.noise[page+"@"+viewport] = diff.Changed
			shots = append(shots, out)
			if diff.Changed > maxNoise {
				l.gate(0, "page is steady enough to compare: "+page, CheckerHost, false,
					fmt.Sprintf("two pictures of the unchanged page differ by %.2f%%", diff.Changed*100), out, again)
				return ask(
					fmt.Sprintf("the page %s looks different each time it loads, so a picture cannot show whether a change broke it", page),
					"Drop "+page+" from the pictures, or make it steady (fixed dates, no animation)?",
				)
			}
		}
	}
	l.gate(0, "before pictures taken", CheckerHost, true,
		fmt.Sprintf("%d pictures (%s), each taken twice to measure noise", len(shots), strings.Join(l.viewports(), " and ")), shots...)
	return nil
}

func linkDetail(pages int, broken []string) string {
	if len(broken) == 0 {
		return fmt.Sprintf("%d addresses", pages)
	}
	return "broken: " + strings.Join(broken, ", ")
}

func (l *loop) writerName() string {
	if l.task.AgentName != "" {
		return l.task.AgentName
	}
	return "agent"
}

func (l *loop) attempt(ctx context.Context, number int, feedback string) (bool, string, error) {
	entry := Attempt{Number: number}
	defer func() { l.record.AttemptLog = append(l.record.AttemptLog, entry) }()
	logDir := filepath.Join(l.dir, fmt.Sprintf("attempt-%d", number))
	if err := os.MkdirAll(logDir, 0o755); err != nil {
		return false, "", err
	}
	workDir := filepath.Join(l.work, fmt.Sprintf("attempt-%d", number), "checkout")
	if err := l.checkout(ctx, l.task.Source, l.record.BaseCommit, workDir); err != nil {
		return false, "", err
	}
	var failures []string
	fail := func(name, detail string) {
		failures = append(failures, name+": "+detail)
		entry.Failed = append(entry.Failed, name)
	}
	finish := func() (bool, string, error) {
		return len(failures) == 0, strings.Join(failures, "\n"), nil
	}

	env := []string{
		"DEVSY_GOAL=" + l.task.Goal,
		"DEVSY_TASK_ID=" + l.task.ID,
		fmt.Sprintf("DEVSY_ATTEMPT=%d", number),
		"DEVSY_FEEDBACK=" + feedback,
		"DEVSY_ANSWER=" + l.task.Answer,
		"DEVSY_ALLOWED_PATHS=" + strings.Join(l.task.Paths, ":"),
	}
	agentLog := filepath.Join(logDir, "agent.log")
	res, err := l.runAgent(ctx, number, workDir, env, agentLog)
	if err != nil {
		return false, "", err
	}
	entry.AgentExit = res.Exit
	entry.AgentSaid = res.Said
	if res.Asked {
		return false, "", ask("the agent stopped to ask a question", entry.AgentSaid)
	}
	if !l.gate(number, "agent finished", CheckerHost, res.Exit == 0, fmt.Sprintf("exit %d", res.Exit), agentLog) {
		fail("agent finished", fmt.Sprintf("the agent exited %d: %s", res.Exit, entry.AgentSaid))
		return finish()
	}

	if _, err := git(ctx, workDir, "add", "-A"); err != nil {
		return false, "", err
	}
	patchPath := filepath.Join(logDir, "change.patch")
	if _, err := git(ctx, workDir, "diff", "--cached", "--binary", "--output="+patchPath, l.record.BaseCommit); err != nil {
		return false, "", err
	}
	rawPatch, err := os.ReadFile(patchPath)
	if err != nil {
		return false, "", err
	}
	patch := string(rawPatch)
	names, err := git(ctx, workDir, "diff", "--cached", "--name-only", l.record.BaseCommit)
	if err != nil {
		return false, "", err
	}
	if names != "" {
		entry.Files = strings.Split(names, "\n")
	}
	if !l.gate(number, "a change exists", CheckerHost, len(entry.Files) > 0, fmt.Sprintf("%d files", len(entry.Files)), patchPath) {
		fail("a change exists", "the agent finished without changing any file")
		return finish()
	}

	var protected, outside []string
	for _, file := range entry.Files {
		if matchesAny(file, l.contract.Protected) {
			protected = append(protected, file)
		}
		if len(l.task.Paths) > 0 && !matchesAny(file, l.task.Paths) {
			outside = append(outside, file)
		}
	}
	if !l.gate(number, "the checks themselves are untouched", CheckerContract, len(protected) == 0, strings.Join(protected, ", "), patchPath) {
		return false, "", ask(
			"the change edits files it is judged by: "+strings.Join(protected, ", "),
			"Review and approve the change to "+strings.Join(protected, ", ")+" yourself, or reject it?",
		)
	}
	var sensitive []string
	for _, file := range entry.Files {
		if matchesAny(file, l.contract.AskBefore) {
			sensitive = append(sensitive, file)
		}
	}
	if len(sensitive) > 0 && !l.approved(sensitive) {
		l.gate(number, "no file that needs a person's yes is changed", CheckerContract, false, strings.Join(sensitive, ", "), patchPath)
		return false, "", ask(
			"the change touches files the project wants a person to approve: "+strings.Join(sensitive, ", "),
			"Allow this change to "+strings.Join(sensitive, ", ")+"? Answer with \"approve "+strings.Join(sensitive, " ")+"\".",
		)
	}
	if l.contract.MaxLines > 0 {
		lines := changedLines(patch)
		if !l.gate(number, "change is no larger than the project allows", CheckerContract, lines <= l.contract.MaxLines,
			fmt.Sprintf("%d changed lines, limit %d", lines, l.contract.MaxLines), patchPath) {
			return false, "", ask(
				fmt.Sprintf("the change is %d lines, more than the %d this project lets through without a person", lines, l.contract.MaxLines),
				"Review this larger change yourself, or split the goal?",
			)
		}
	}
	if !l.gate(number, "change stays inside the allowed paths", CheckerHost, len(outside) == 0, strings.Join(outside, ", "), patchPath) {
		fail("change stays inside the allowed paths", "files outside "+strings.Join(l.task.Paths, ", ")+": "+strings.Join(outside, ", "))
		return finish()
	}

	verifyDir := filepath.Join(l.work, fmt.Sprintf("attempt-%d", number), "verify")
	if err := l.checkout(ctx, l.task.Source, l.record.BaseCommit, verifyDir); err != nil {
		return false, "", err
	}
	if _, err := git(ctx, verifyDir, "apply", "--index", "--binary", patchPath); err != nil {
		return false, "", fmt.Errorf("apply the agent's change to a clean copy: %w", err)
	}
	tree, err := git(ctx, verifyDir, "write-tree")
	if err != nil {
		return false, "", err
	}
	message := fmt.Sprintf("goal(%s): %s", l.task.ID, l.task.Goal)
	commit, err := git(ctx, verifyDir,
		"-c", "user.name=Devsy goal", "-c", "user.email=goal@devsy.invalid",
		"commit-tree", tree, "-p", l.record.BaseCommit, "-m", message)
	if err != nil {
		return false, "", err
	}
	entry.Commit = commit
	if _, err := git(ctx, verifyDir, "checkout", "-q", "--detach", commit); err != nil {
		return false, "", err
	}
	if _, err := git(ctx, l.task.Source, "fetch", "-q", verifyDir, "+"+commit+":"+l.attemptRef(number)); err != nil {
		return false, "", fmt.Errorf("save the change beside the source: %w", err)
	}
	if l.contract.Test != "" {
		testLog := filepath.Join(logDir, "test.log")
		res, err := l.projectShell(ctx, verifyDir, l.contract.Test, testLog, commandTimeout)
		if err != nil {
			return false, "", err
		}
		if !l.gate(number, "tests pass in a clean copy", CheckerHost, res.Exit == 0, fmt.Sprintf("exit %d", res.Exit), testLog) {
			fail("tests pass in a clean copy", lastBytes([]byte(res.Output), 600))
		}
	}
	for _, check := range l.checks {
		if check.Stage != StageTest {
			continue
		}
		logPath := filepath.Join(logDir, "checks", check.Name+".log")
		passed, detail, err := l.runCheck(ctx, check, verifyDir, "", logPath)
		if err != nil {
			return false, "", err
		}
		if !l.gate(number, check.Kind+" check: "+check.Name, CheckerHost, passed, detail, logPath) {
			fail(check.Name, "the check `"+check.Run+"` failed in a clean copy")
		}
	}
	if !l.deploys() {
		if len(failures) == 0 && l.task.Reviewer != "" {
			if err := l.review(ctx, number, verifyDir, patchPath, logDir, fail); err != nil {
				return false, "", err
			}
		}
		return finish()
	}
	buildLog := filepath.Join(logDir, "build.log")
	ok, detail, err := l.build(ctx, verifyDir, buildLog)
	if err != nil {
		return false, "", err
	}
	if !l.gate(number, "builds in a clean copy", CheckerHost, ok, detail, buildLog) {
		fail("builds in a clean copy", detail)
	}
	if len(failures) > 0 {
		return finish()
	}

	release := fmt.Sprintf("%s-%s", l.task.ID, commit[:10])
	address, err := l.target.Preview(ctx, release, filepath.Join(verifyDir, l.contract.Output))
	if err != nil {
		l.gate(number, "deploys as a running version", CheckerHost, false, err.Error())
		fail("deploys as a running version", err.Error())
		return finish()
	}
	entry.Preview = release
	status, _, err := fetch(ctx, address+"/")
	healthy := err == nil && status == http.StatusOK
	if !l.gate(number, "deploys as a running version", CheckerHost, healthy, fmt.Sprintf("%s answered HTTP %d", address, status)) {
		fail("deploys as a running version", fmt.Sprintf("the running version answered HTTP %d on /", status))
		return finish()
	}
	l.liveChecks(ctx, number, verifyDir, address, logDir, "running version", fail)
	if err := l.pictures(ctx, number, address, fail); err != nil {
		return false, "", err
	}
	if len(failures) == 0 && l.task.Reviewer != "" {
		if err := l.review(ctx, number, verifyDir, patchPath, logDir, fail); err != nil {
			return false, "", err
		}
	}
	return finish()
}

func (l *loop) liveChecks(
	ctx context.Context,
	number int,
	dir, address, logDir, where string,
	fail failFunc,
) {
	for _, check := range l.checks {
		if check.Stage != StageLive {
			continue
		}
		logPath := filepath.Join(logDir, "checks", strings.ReplaceAll(where, " ", "-")+"-"+check.Name+".log")
		passed, detail, err := l.runCheck(ctx, check, dir, address, logPath)
		if err != nil {
			passed, detail = false, err.Error()
		}
		name := fmt.Sprintf("%s check on the %s: %s", check.Kind, where, check.Name)
		if !l.gate(number, name, CheckerHost, passed, detail, logPath) {
			fail(check.Name, fmt.Sprintf("the %s check `%s` failed against the %s", check.Kind, check.Run, where))
		}
	}
	pages, broken := crawl(ctx, address, l.contract.Pages)
	if !l.gate(number, "links resolve on the "+where, CheckerHost, len(broken) == 0, linkDetail(pages, broken)) {
		fail("links resolve", "broken links on the "+where+": "+strings.Join(broken, ", "))
	}
}

func (l *loop) pictures(ctx context.Context, number int, address string, fail failFunc) error {
	expected := map[string]bool{}
	for _, page := range l.task.Pages {
		expected[page] = true
	}
	pages := append([]string{}, l.contract.Pages...)
	for _, page := range l.task.Pages {
		if !contains(pages, page) {
			pages = append(pages, page)
		}
	}
	sort.Strings(pages)
	for _, page := range pages {
		changed, compared := false, false
		var shots []string
		for _, viewport := range l.viewports() {
			differs, had, err := l.picture(ctx, number, address, page, viewport, expected[page], fail)
			if err != nil {
				return err
			}
			changed = changed || differs
			compared = compared || had
			shots = append(shots, l.shotPath(number, page, viewport))
		}
		if expected[page] && compared {
			if !l.gate(number, "page changed as the goal says: "+page, CheckerHost, changed,
				"compared at "+strings.Join(l.viewports(), ", "), shots...) {
				fail("picture of "+page, "the goal says "+page+" should look different, but its pictures are identical to before at every size")
			}
		}
		if err := l.sameText(ctx, number, address, page, expected[page], fail); err != nil {
			return err
		}
	}
	return nil
}

func (l *loop) sameText(ctx context.Context, number int, address, page string, expected bool, fail failFunc) error {
	before, known := l.baseText[page]
	if expected || !known {
		return nil
	}
	status, body, err := fetch(ctx, address+page)
	if err != nil {
		return err
	}
	after := pageText(body)
	same := status == http.StatusOK && after == before
	detail := "title and text are the same as before"
	if !same {
		detail = "differs: " + firstDifference(before, after)
	}
	if !l.gate(number, "page reads the same as before: "+page, CheckerHost, same, detail) {
		fail("text of "+page, fmt.Sprintf(
			"the page %s was not part of the goal but its title or text changed (%s); only %s may change",
			page, detail, strings.Join(l.task.Pages, ", ")))
	}
	return nil
}

type failFunc func(name, detail string)

func (l *loop) picture(
	ctx context.Context,
	number int,
	address, page, viewport string,
	expected bool,
	fail failFunc,
) (bool, bool, error) {
	label := page + " at " + viewport
	before := l.shotPath(0, page, viewport)
	after := l.shotPath(number, page, viewport)
	diffPath := strings.TrimSuffix(after, ".png") + ".diff.png"
	if err := photograph(ctx, l.browser, address+page, after, viewport); err != nil {
		return false, false, err
	}
	if _, err := os.Stat(before); err != nil {
		blank, err := isBlank(after)
		if err != nil {
			return false, false, err
		}
		if !l.gate(number, "new page renders: "+label, CheckerHost, !blank, "no before picture: the page is new", after) {
			fail("picture of "+label, "the new page "+page+" renders blank")
		}
		return false, false, nil
	}
	diff, err := comparePictures(before, after, diffPath)
	if err != nil {
		return false, false, err
	}
	allowed := l.noise[page+"@"+viewport] * 2
	detail := fmt.Sprintf("%.2f%% of the picture differs", diff.Changed*100)
	if allowed > 0 {
		detail += fmt.Sprintf(" (up to %.2f%% is this page's own noise)", allowed*100)
	}
	switch {
	case diff.Blank:
		l.gate(number, "page renders: "+label, CheckerHost, false, "the page is blank", before, after, diffPath)
		fail("picture of "+label, "the page "+page+" renders blank in the running version")
	case expected:
	default:
		if !l.gate(number, "page looks the same as before: "+label, CheckerHost, diff.Changed <= allowed, detail, before, after, diffPath) {
			fail("picture of "+label, fmt.Sprintf(
				"the page %s was not part of the goal but %s; only %s may change",
				page, detail, strings.Join(l.task.Pages, ", ")))
		}
	}
	return diff.Changed > allowed, true, nil
}

func isBlank(path string) (bool, error) {
	img, err := loadPNG(path)
	if err != nil {
		return false, err
	}
	bounds := img.Bounds()
	first := img.At(bounds.Min.X, bounds.Min.Y)
	for y := bounds.Min.Y; y < bounds.Max.Y; y += 4 {
		for x := bounds.Min.X; x < bounds.Max.X; x += 4 {
			if !sameColor(img.At(x, y), first) {
				return false, nil
			}
		}
	}
	return true, nil
}

func contains(list []string, item string) bool {
	for _, entry := range list {
		if entry == item {
			return true
		}
	}
	return false
}

func (l *loop) review(
	ctx context.Context,
	number int,
	dir, patchPath, logDir string,
	fail failFunc,
) error {
	env := []string{
		"DEVSY_GOAL=" + l.task.Goal,
		"DEVSY_PATCH=" + patchPath,
		"DEVSY_EVIDENCE=" + l.dir,
		fmt.Sprintf("DEVSY_ATTEMPT=%d", number),
	}
	logPath := filepath.Join(logDir, "review.log")
	res, err := runShell(ctx, dir, env, l.task.Reviewer, logPath, agentTimeout)
	if err != nil {
		return err
	}
	checker := "reviewer " + l.task.ReviewerName
	if !l.gate(number, "a second agent agrees the goal is met", checker, res.Exit == 0, res.lastLine(), logPath) {
		fail("review", "the reviewer rejected the change: "+res.lastLine())
	}
	return nil
}

func (l *loop) deliver(ctx context.Context, attempt Attempt) error {
	number := attempt.Number
	branch := "goal/" + l.task.ID
	if _, err := git(ctx, l.task.Source, "update-ref", "refs/heads/"+branch, attempt.Commit); err != nil {
		return fmt.Errorf("bring the change back as %s: %w", branch, err)
	}
	l.record.Branch = branch
	l.record.Commit = attempt.Commit
	l.record.Deployment = &Deployment{Target: l.target.Name(), Release: attempt.Preview}
	l.gate(number, "change saved as branch "+branch, CheckerHost, true, attempt.Commit[:10])
	if l.task.Deliver != DeliverMerge {
		return nil
	}

	ref := "refs/heads/" + l.task.Base
	journal, err := json.Marshal(releaseJournal{
		Base: l.task.Base, BaseCommit: l.record.BaseCommit, Commit: attempt.Commit, Release: attempt.Preview,
	})
	if err != nil {
		return err
	}
	if err := os.WriteFile(journalPath(l.stateDir, l.task.ID), journal, 0o644); err != nil {
		return err
	}
	defer os.Remove(journalPath(l.stateDir, l.task.ID))
	if l.beforeRelease != nil {
		if err := l.beforeRelease(); err != nil {
			return err
		}
	}
	if _, err := git(ctx, l.task.Source, "update-ref", ref, attempt.Commit, l.record.BaseCommit); err != nil {
		l.gate(number, "base has not moved since the checks ran", CheckerHost, false, err.Error())
		return &stop{
			outcome: OutcomeRejected,
			reason:  "the base moved while the change was being checked, so the evidence no longer describes what would be delivered; run again on the new base",
		}
	}
	l.gate(number, "base has not moved since the checks ran", CheckerHost, true, l.task.Base+" now at "+attempt.Commit[:10])
	if !l.deploys() {
		l.record.Deployment = nil
		return nil
	}
	address, err := l.target.Promote(ctx, attempt.Preview)
	if err != nil {
		_, _ = git(ctx, l.task.Source, "update-ref", ref, l.record.BaseCommit, attempt.Commit)
		return &stop{outcome: OutcomeRejected, reason: "the release could not be made live, and the base was put back: " + err.Error()}
	}
	l.record.Deployment.URL = address
	l.record.Deployment.Promoted = true
	var failures []string
	fail := func(name, detail string) { failures = append(failures, name+": "+detail) }
	verifyDir := filepath.Join(l.work, fmt.Sprintf("attempt-%d", number), "verify")
	l.liveChecks(ctx, number, verifyDir, address, filepath.Join(l.dir, fmt.Sprintf("attempt-%d", number)), "live site", fail)
	if len(failures) == 0 {
		return nil
	}
	rollbackErr := l.target.Rollback(ctx)
	_, refErr := git(ctx, l.task.Source, "update-ref", ref, l.record.BaseCommit, attempt.Commit)
	l.record.Deployment.RolledBack = rollbackErr == nil
	l.record.Deployment.Promoted = false
	l.gate(number, "live site put back to the earlier release", CheckerHost, rollbackErr == nil && refErr == nil,
		fmt.Sprint(errors.Join(rollbackErr, refErr)))
	if rollbackErr != nil || refErr != nil {
		return ask(
			"the live site failed its checks after release and could not be put back automatically",
			"The live site may be broken: check it and roll back by hand?",
		)
	}
	return &stop{
		outcome: OutcomeRejected,
		reason:  "the change passed on its own running version but failed on the live site, so it was rolled back:\n" + strings.Join(failures, "\n"),
	}
}

func (l *loop) attemptRef(number int) string {
	return fmt.Sprintf("refs/devsy/goals/%s/attempt-%d", l.task.ID, number)
}

func (l *loop) cleanup(ctx context.Context) {
	l.deleteWorkspaces(ctx)
	for number := 1; number <= l.record.Attempts; number++ {
		_, _ = git(ctx, l.task.Source, "update-ref", "-d", l.attemptRef(number))
	}
	keep := ""
	if l.record.Deployment != nil {
		keep = l.record.Deployment.Release
	}
	_ = l.target.Remove(ctx, l.task.ID+"-base")
	for _, attempt := range l.record.AttemptLog {
		if attempt.Preview != "" && attempt.Preview != keep {
			_ = l.target.Remove(ctx, attempt.Preview)
		}
	}
	if keep != "" && l.task.Deliver != DeliverMerge {
		_ = l.target.Remove(ctx, keep)
	}
	l.target.Close()
	_ = os.RemoveAll(l.work)
}

func (l *loop) hasPlanner() bool {
	return l.task.Planner != "" || (l.task.PlannerName != "" && l.task.Workspace != nil)
}

func (l *loop) unprovable() error {
	return ask(
		"nothing says how to tell that the goal was met: there is no goal check and no page that should change",
		"What should be true, or look different, when this goal is done?",
	)
}

func (l *loop) run(ctx context.Context) error {
	if l.task.Reviewer != "" && (l.task.ReviewerName == "" || l.task.ReviewerName == l.writerName()) {
		return ask(
			"the reviewer is the same agent that writes the change, so its approval would not count",
			"Name a different agent as reviewer, or run without one?",
		)
	}
	if l.hasPlanner() && (l.task.PlannerName == "" || l.task.PlannerName == l.writerName()) {
		return ask(
			"the planner is the same agent that writes the change, so it would be writing its own exam",
			"Name a different agent as planner, or give the checks yourself?",
		)
	}
	contract, err := loadContract(ctx, l.task.Source, l.record.BaseCommit)
	if err != nil {
		return err
	}
	l.contract = contract
	l.mergeChecks()
	if !l.hasGoalCheck() && len(l.task.Pages) == 0 && !l.hasPlanner() {
		return l.unprovable()
	}
	if contract.Deploy != nil {
		l.target = &commandTarget{commands: *contract.Deploy, workDir: l.dir, logDir: filepath.Join(l.dir, "deploy")}
	} else {
		target, err := newLocalTarget(l.targetAt)
		if err != nil {
			return err
		}
		l.target = target
	}
	if l.wrap != nil {
		l.target = l.wrap(l.target)
	}
	defer l.cleanup(context.WithoutCancel(ctx))
	if err := l.baseline(ctx); err != nil {
		return err
	}
	if err := l.plan(ctx); err != nil {
		return err
	}
	if !l.hasGoalCheck() && len(l.task.Pages) == 0 {
		return l.unprovable()
	}
	if err := l.baselineChecks(ctx); err != nil {
		return err
	}
	feedback := l.task.Feedback
	for number := 1; number <= l.task.MaxAttempts; number++ {
		l.record.Attempts = number
		ok, failures, err := l.attempt(ctx, number, feedback)
		if err != nil {
			return err
		}
		if ok {
			return l.deliver(ctx, l.record.AttemptLog[len(l.record.AttemptLog)-1])
		}
		feedback = strings.TrimSpace(l.task.Feedback + "\nAttempt " + fmt.Sprint(number) + " was rejected:\n" + failures)
		if err := os.WriteFile(filepath.Join(l.dir, fmt.Sprintf("attempt-%d", number), "feedback.txt"), []byte(feedback+"\n"), 0o644); err != nil {
			return err
		}
	}
	return &stop{
		outcome: OutcomeRejected,
		reason:  fmt.Sprintf("no attempt passed every check in %d tries; the last one failed on:\n%s", l.task.MaxAttempts, feedback),
	}
}

type releaseJournal struct {
	Base       string `json:"base"`
	BaseCommit string `json:"baseCommit"`
	Commit     string `json:"commit"`
	Release    string `json:"release"`
}

func journalPath(stateDir, id string) string {
	return filepath.Join(stateDir, id+".releasing.json")
}

func interruptedRelease(ctx context.Context, stateDir string, task Task) error {
	raw, err := os.ReadFile(journalPath(stateDir, task.ID))
	if err != nil {
		return nil
	}
	var journal releaseJournal
	if err := json.Unmarshal(raw, &journal); err != nil {
		return fmt.Errorf("read %s: %w", journalPath(stateDir, task.ID), err)
	}
	now, _ := git(ctx, task.Source, "rev-parse", "--verify", "refs/heads/"+journal.Base)
	where := "the base is somewhere else (" + now + ")"
	switch now {
	case journal.Commit:
		where = "the base already points at the change"
	case journal.BaseCommit:
		where = "the base still points at the commit before the change"
	}
	return ask(
		fmt.Sprintf(
			"an earlier run of this task was stopped while it was releasing %s (commit %s); %s, and the live site was not checked",
			journal.Release, journal.Commit, where),
		"Check the live site and the base, then run again with --fresh to start over?",
	)
}

func (l *loop) approved(files []string) bool {
	answer := strings.Fields(l.task.Answer)
	if len(answer) == 0 || answer[0] != "approve" {
		return false
	}
	for _, file := range files {
		if !contains(answer[1:], file) {
			return false
		}
	}
	return true
}

func changedLines(patch string) int {
	count := 0
	for _, line := range strings.Split(patch, "\n") {
		added := strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++")
		removed := strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---")
		if added || removed {
			count++
		}
	}
	return count
}
