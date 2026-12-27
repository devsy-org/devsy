package goal

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
)

type try struct {
	l         *loop
	number    int
	feedback  string
	entry     Attempt
	logDir    string
	workDir   string
	verifyDir string
	patchPath string
	patch     string
	address   string
	failures  []string
	halted    bool
}

func (l *loop) newTry(number int) *try {
	return &try{
		l: l, number: number, entry: Attempt{Number: number},
		logDir:    filepath.Join(l.dir, attemptFolder(number)),
		workDir:   filepath.Join(l.work, attemptFolder(number), "checkout"),
		verifyDir: filepath.Join(l.work, attemptFolder(number), "verify"),
	}
}

func (t *try) fail(name, detail string) {
	t.failures = append(t.failures, name+": "+detail)
	t.entry.Failed = append(t.entry.Failed, name)
}

func (t *try) halt(name, detail string) {
	t.fail(name, detail)
	t.halted = true
}

func (t *try) host(name string, passed bool, detail string) finding {
	return finding{t.number, name, CheckerHost, passed, detail}
}

func (l *loop) attempt(
	ctx context.Context,
	number int,
	feedback string,
) (ok bool, failures string, err error) {
	t := l.newTry(number)
	t.feedback = feedback
	defer func() { l.record.AttemptLog = append(l.record.AttemptLog, t.entry) }()
	steps := []func(context.Context) error{
		t.write, t.diff, t.rules, t.cleanCopy, t.tests, t.buildCopy, t.runningVersion, t.review,
		t.intact,
	}
	for _, step := range steps {
		if err := step(ctx); err != nil {
			return false, "", err
		}
		if t.halted {
			break
		}
	}
	return len(t.failures) == 0, strings.Join(t.failures, "\n"), nil
}

func (t *try) write(ctx context.Context) error {
	l := t.l
	if err := os.MkdirAll(t.logDir, 0o750); err != nil {
		return err
	}
	if err := l.checkout(ctx, l.record.BaseCommit, t.workDir); err != nil {
		return err
	}
	env := []string{
		"DEVSY_GOAL=" + l.task.Goal,
		"DEVSY_TASK_ID=" + l.task.ID,
		fmt.Sprintf("DEVSY_ATTEMPT=%d", t.number),
		"DEVSY_FEEDBACK=" + t.feedback,
		"DEVSY_ANSWER=" + l.task.Answer,
		"DEVSY_ALLOWED_PATHS=" + strings.Join(l.task.Paths, ":"),
	}
	agentLog := filepath.Join(t.logDir, "agent.log")
	res, err := l.runAgent(
		ctx,
		agentRun{number: t.number, dir: t.workDir, env: env, logPath: agentLog},
	)
	if err != nil {
		return err
	}
	t.entry.AgentExit = res.Exit
	t.entry.AgentSaid = res.Said
	if err := l.countAgentRun(agentLog, l.task.Agent); err != nil {
		return err
	}
	if res.Asked {
		return ask("the agent stopped to ask a question", res.Said)
	}
	const name = "agent finished"
	if !l.gate(t.host(name, res.Exit == 0, fmt.Sprintf("exit %d", res.Exit)), agentLog) {
		t.halt(name, fmt.Sprintf("the agent exited %d: %s", res.Exit, res.Said))
	}
	return nil
}

func (t *try) diff(ctx context.Context) error {
	base := t.l.record.BaseCommit
	if err := t.l.stageCheckout(ctx, t.workDir, base, "-A"); err != nil {
		return err
	}
	t.patchPath = filepath.Join(t.logDir, "change.patch")
	if _, err := t.l.captureGit(
		ctx,
		t.workDir,
		"diff",
		"--cached",
		"--binary",
		"--output="+t.patchPath,
		base,
	); err != nil {
		return err
	}
	raw, err := os.ReadFile(t.patchPath)
	if err != nil {
		return err
	}
	t.patch = string(raw)
	names, err := t.l.captureGit(
		ctx,
		t.workDir,
		"diff",
		"--cached",
		"--name-only",
		"--no-renames",
		"-z",
		base,
	)
	if err != nil {
		return err
	}
	if names = strings.TrimSuffix(names, "\x00"); names != "" {
		t.entry.Files = strings.Split(names, "\x00")
	}
	const name = "a change exists"
	count := len(t.entry.Files)
	if !t.l.gate(t.host(name, count > 0, fmt.Sprintf("%d files", count)), t.patchPath) {
		t.halt(name, "the agent finished without changing any file")
	}
	return nil
}

func (t *try) matching(patterns []string) []string {
	var found []string
	for _, file := range t.entry.Files {
		if matchesAny(file, patterns) {
			found = append(found, file)
		}
	}
	return found
}

func (l *loop) namedInCommands() []string {
	var named []string
	commands := l.contract.Test + " " + l.contract.Build
	for _, word := range strings.FieldsFunc(commands, func(r rune) bool {
		return unicode.IsSpace(r) || strings.ContainsRune(`"'=;&|()<>`, r)
	}) {
		named = append(named, strings.TrimPrefix(word, "./"))
	}
	return named
}

func (t *try) judgedBy() []string {
	found := t.matching(t.l.contract.Protected)
	named := t.l.namedInCommands()
	for _, file := range t.entry.Files {
		if slices.Contains(named, file) && !slices.Contains(found, file) {
			found = append(found, file)
		}
	}
	return found
}

func (t *try) intact(ctx context.Context) error {
	if t.entry.Commit == "" || len(t.failures) > 0 {
		return nil
	}
	if err := t.l.stageCheckout(ctx, t.verifyDir, t.entry.Commit, "-u"); err != nil {
		return err
	}
	changed, err := t.l.captureGit(
		ctx, t.verifyDir, "diff", "--cached", "--name-only", t.entry.Commit,
	)
	if err != nil {
		return err
	}
	const name = "the checked files are still the delivered commit"
	if !t.l.gate(t.host(name, changed == "", strings.TrimSpace(changed))) {
		t.fail(
			name,
			"a test, build or review command changed tracked files while checking, so the "+
				"checks no longer describe the commit: "+changed,
		)
	}
	return nil
}

func (t *try) contract(name string, passed bool, detail string) bool {
	return t.l.gate(finding{t.number, name, CheckerContract, passed, detail}, t.patchPath)
}

func (t *try) rules(_ context.Context) error {
	l := t.l
	protected := strings.Join(t.judgedBy(), ", ")
	if !t.contract("the checks themselves are untouched", protected == "", protected) {
		return ask(
			"the change edits files it is judged by: "+protected,
			"Review and approve the change to "+protected+" yourself, or reject it?",
		)
	}
	if sensitive := t.matching(l.contract.AskBefore); len(sensitive) > 0 && !l.approved(sensitive) {
		listed := strings.Join(sensitive, ", ")
		t.contract("no file that needs a person's yes is changed", false, listed)
		return ask(
			"the change touches files the project wants a person to approve: "+listed,
			"Allow this change to "+listed+"? Answer with \"approve "+strings.Join(
				sensitive,
				" ",
			)+"\".",
		)
	}
	if err := t.size(); err != nil {
		return err
	}
	t.insidePaths()
	return nil
}

func (t *try) size() error {
	limit := t.l.contract.MaxLines
	if limit <= 0 {
		return nil
	}
	lines := changedLines(t.patch)
	detail := fmt.Sprintf("%d changed lines, limit %d", lines, limit)
	if t.contract("change is no larger than the project allows", lines <= limit, detail) {
		return nil
	}
	return ask(
		fmt.Sprintf(
			"the change is %d lines, more than the %d this project lets through without a person",
			lines,
			limit,
		),
		"Review this larger change yourself, or split the goal?",
	)
}

func (t *try) insidePaths() {
	task := t.l.task
	var outside []string
	for _, file := range t.entry.Files {
		if !strings.HasPrefix(file, task.subpath) ||
			(len(task.Paths) > 0 && !matchesAny(file, task.Paths)) {
			outside = append(outside, file)
		}
	}
	const name = "change stays inside the allowed paths"
	listed := strings.Join(outside, ", ")
	if !t.l.gate(t.host(name, len(outside) == 0, listed), t.patchPath) {
		t.halt(name, "files outside the allowed paths: "+listed)
	}
}

func (t *try) cleanCopy(ctx context.Context) error {
	l := t.l
	base := l.record.BaseCommit
	if err := l.checkout(ctx, base, t.verifyDir); err != nil {
		return err
	}
	if _, err := isolatedGit(
		ctx,
		t.verifyDir,
		nil,
		"apply",
		"--index",
		"--binary",
		t.patchPath,
	); err != nil {
		return fmt.Errorf("apply the agent's change to a clean copy: %w", err)
	}
	tree, err := isolatedGit(ctx, t.verifyDir, nil, "write-tree")
	if err != nil {
		return err
	}
	message := fmt.Sprintf("goal(%s): %s", l.task.ID, l.task.Goal)
	commit, err := isolatedGit(ctx, t.verifyDir, nil,
		"-c", gitIdentity, "-c", gitEmail, "commit-tree", tree, "-p", base, "-m", message)
	if err != nil {
		return err
	}
	t.entry.Commit = commit
	if _, err := isolatedGit(
		ctx,
		t.verifyDir,
		nil,
		"checkout",
		"-q",
		"--detach",
		commit,
	); err != nil {
		return err
	}
	ref := "+" + commit + ":" + l.attemptRef(t.number)
	if _, err := isolatedGit(ctx, l.task.Source, nil, "fetch", "-q", "--no-tags",
		"--no-recurse-submodules", "--", t.verifyDir, ref); err != nil {
		return fmt.Errorf("save the change beside the source: %w", err)
	}
	return nil
}

func (t *try) tests(ctx context.Context) error {
	l := t.l
	if l.contract.Test != "" {
		testLog := filepath.Join(t.logDir, "test.log")
		res, err := l.projectShell(ctx, command{
			dir: t.verifyDir, run: l.contract.Test, logPath: testLog, timeout: commandTimeout,
		})
		if err != nil {
			return err
		}
		const name = "tests pass in a clean copy"
		if !l.gate(t.host(name, res.Exit == 0, fmt.Sprintf("exit %d", res.Exit)), testLog) {
			t.fail(name, lastBytes([]byte(res.Output), failureTail))
		}
	}
	for _, check := range l.checks {
		if check.Stage != StageTest {
			continue
		}
		logPath := filepath.Join(t.logDir, checksFolder, check.Name+".log")
		passed, detail, err := l.runCheck(
			ctx,
			checkRun{check: check, dir: t.verifyDir, logPath: logPath},
		)
		if err != nil {
			return err
		}
		if !l.gate(t.host(check.Kind+" check: "+check.Name, passed, detail), logPath) {
			t.fail(check.Name, fmt.Sprintf("the check %#q failed in a clean copy", check.Run))
		}
	}
	return nil
}

func (t *try) buildCopy(ctx context.Context) error {
	if !t.l.deploys() {
		return nil
	}
	buildLog := filepath.Join(t.logDir, "build.log")
	ok, detail, err := t.l.build(ctx, t.verifyDir, buildLog)
	if err != nil {
		return err
	}
	const name = "builds in a clean copy"
	if !t.l.gate(t.host(name, ok, detail), buildLog) {
		t.fail(name, detail)
	}
	t.halted = len(t.failures) > 0
	return nil
}

func (t *try) runningVersion(ctx context.Context) error {
	l := t.l
	if !l.deploys() {
		return nil
	}
	const name = "deploys as a running version"
	release := fmt.Sprintf("%s-%s", l.task.ID, t.entry.Commit[:shortCommit])
	t.entry.Preview = release
	address, err := l.target.Preview(ctx, release, l.output(t.verifyDir))
	if err != nil {
		l.gate(t.host(name, false, err.Error()))
		t.halt(name, err.Error())
		return nil
	}
	status, _, err := fetch(ctx, address+"/")
	healthy := err == nil && status == http.StatusOK
	if !l.gate(t.host(name, healthy, fmt.Sprintf("%s answered HTTP %d", address, status))) {
		t.halt(name, fmt.Sprintf("the running version answered HTTP %d on /", status))
		return nil
	}
	t.address = address
	t.liveChecks(ctx, "running version")
	return t.pictures(ctx)
}

func (t *try) liveChecks(ctx context.Context, where string) {
	l := t.l
	for _, check := range l.checks {
		if check.Stage != StageLive {
			continue
		}
		logName := strings.ReplaceAll(where, " ", "-") + "-" + check.Name + ".log"
		logPath := filepath.Join(t.logDir, checksFolder, logName)
		passed, detail, err := l.runCheck(ctx, checkRun{
			check: check, dir: t.verifyDir, address: t.address, logPath: logPath,
		})
		if err != nil {
			passed, detail = false, err.Error()
		}
		name := fmt.Sprintf("%s check on the %s: %s", check.Kind, where, check.Name)
		if !l.gate(t.host(name, passed, detail), logPath) {
			t.fail(
				check.Name,
				fmt.Sprintf("the %s check %#q failed against the %s", check.Kind, check.Run, where),
			)
		}
	}
	pages, broken := crawl(ctx, t.address, l.allPages())
	if !l.gate(t.host("links resolve on the "+where, len(broken) == 0, linkDetail(pages, broken))) {
		t.fail("links resolve", "broken links on the "+where+": "+strings.Join(broken, ", "))
	}
}

func (t *try) review(ctx context.Context) error {
	l := t.l
	if len(t.failures) > 0 || l.task.Reviewer == "" {
		return nil
	}
	if err := l.withinLimits(); err != nil {
		return err
	}
	env := []string{
		"DEVSY_GOAL=" + l.task.Goal,
		"DEVSY_PATCH=" + t.patchPath,
		"DEVSY_EVIDENCE=" + l.dir,
		fmt.Sprintf("DEVSY_ATTEMPT=%d", t.number),
	}
	logPath := filepath.Join(t.logDir, "review.log")
	dir := t.verifyDir
	if l.origin != "" {
		dir = l.neutralDir()
	}
	res, err := runShell(ctx, command{
		dir: dir, env: env, run: l.task.Reviewer, logPath: logPath, timeout: l.agentTime(),
	})
	if err != nil {
		return err
	}
	if err := l.countAgentRun(logPath, l.task.Reviewer); err != nil {
		return err
	}
	agreed := finding{
		t.number, "a second agent agrees the goal is met", "reviewer " + l.task.ReviewerName,
		res.Exit == 0, res.lastLine(),
	}
	if !l.gate(agreed, logPath) {
		t.fail("review", "the reviewer rejected the change: "+res.lastLine())
	}
	return nil
}
