package goal

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const (
	agentAskExit     = 10
	agentTimeout     = 30 * time.Minute
	commandTimeout   = 10 * time.Minute
	checkTimeout     = 2 * time.Minute
	maxNoise         = 0.02
	percent          = 100
	secondsPerMinute = 60
	shortCommit      = 10
	baselineFolder   = "baseline"
	checksFolder     = "checks"
	contractFile     = ".devsy/delivery.json"
	gitIdentity      = "user.name=Devsy goal"
	gitEmail         = "user.email=goal@devsy.invalid"
	gitUpdateRef     = "update-ref"
	headsPrefix      = "refs/heads/"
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

func reject(reason string) error {
	return &stop{outcome: OutcomeRejected, reason: reason}
}

type loop struct {
	task           Task
	contract       Contract
	stateDir       string
	dir            string
	work           string
	target         Target
	targetAt       string
	record         *Record
	progress       io.Writer
	browser        string
	checks         []Check
	unrecovered    bool
	journalWritten bool
	baseDir        string
	baseURL        string
	noise          map[string]float64
	baseText       map[string]string
	planned        map[string]bool
	workspaces     map[string]string
	beforeRelease  func() error
	resumedAt      time.Time
	previousTime   time.Duration
	pictureCache   string
	wrap           func(Target) Target
	remote         *remoteBase
	origin         string
	trustSource    string
	trustErr       error
	previous       *Record
	captureRepo    string
}

type finding struct {
	attempt int
	name    string
	checker string
	passed  bool
	detail  string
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

func (l *loop) gate(f finding, files ...string) bool {
	l.record.Gates = append(l.record.Gates, Gate{
		Attempt: f.attempt, Name: f.name, Checker: f.checker, Passed: f.passed,
		Detail: f.detail, Evidence: l.evidence(files...),
	})
	mark := "pass"
	if !f.passed {
		mark = "FAIL"
	}
	where := baselineFolder
	if f.attempt > 0 {
		where = fmt.Sprintf("attempt %d", f.attempt)
	}
	_, _ = fmt.Fprintf(
		l.progress,
		"[%s] %s  %s (checked by %s) %s\n",
		where,
		mark,
		f.name,
		f.checker,
		f.detail,
	)
	return f.passed
}

func loadContract(ctx context.Context, source, commit string) (Contract, error) {
	var contract Contract
	raw, err := git(ctx, source, "show", commit+":"+contractFile)
	if err != nil {
		return contract, ask(
			"the base commit has no "+contractFile+", so nothing says how to build, deploy or check this project",
			"Add "+contractFile+" to the project (build, output, test, checks, pages)?",
		)
	}
	if err := json.Unmarshal([]byte(raw), &contract); err != nil {
		return contract, fmt.Errorf("read %s: %w", contractFile, err)
	}
	if (contract.Build == "") != (contract.Output == "") {
		return contract, errors.New(
			contractFile + " needs build and output together, or neither for a project with nothing to deploy",
		)
	}
	if contract.Build == "" && contract.Test == "" {
		return contract, errors.New(
			contractFile + " needs a test command when there is nothing to deploy",
		)
	}
	contract.Protected = append(contract.Protected, ".devsy/")
	return contract, nil
}

func withDefaults(check Check, kind string) Check {
	if check.Kind == "" {
		check.Kind = kind
	}
	if check.Stage == "" {
		check.Stage = StageLive
	}
	return check
}

func (l *loop) mergeChecks() {
	for _, check := range l.contract.Checks {
		l.checks = append(l.checks, withDefaults(check, KindGuard))
	}
	for _, check := range l.task.Checks {
		l.checks = append(l.checks, withDefaults(check, KindGoal))
	}
}

func (l *loop) checkProblem() string {
	names := map[string]bool{}
	for _, check := range l.checks {
		switch {
		case check.Stage != StageTest && check.Stage != StageLive:
			return fmt.Sprintf(
				"the check %q has the stage %q; a stage is test or live",
				check.Name,
				check.Stage,
			)
		case check.Name == "" || strings.ContainsAny(check.Name, `/\`):
			return fmt.Sprintf("the check name %q is empty or holds a slash", check.Name)
		case names[check.Name]:
			return fmt.Sprintf(
				"two checks are named %q; every check needs its own name",
				check.Name,
			)
		}
		names[check.Name] = true
	}
	return ""
}

func (l *loop) pageProblem() string {
	shots := map[string]string{}
	for _, page := range l.allPages() {
		name := strings.ToLower(shotName(page))
		if other, taken := shots[name]; taken {
			return fmt.Sprintf(
				"the pages %s and %s would share one picture name; drop one of them",
				other,
				page,
			)
		}
		shots[name] = page
	}
	return ""
}

func (l *loop) validate() error {
	problem := l.checkProblem()
	if problem == "" {
		problem = l.pageProblem()
	}
	if problem == "" {
		return nil
	}
	return ask(
		problem,
		"Fix the checks or pages in the contract, the task or the plan, then run again?",
	)
}

func (l *loop) allPages() []string {
	pages := slices.Clone(l.contract.Pages)
	for _, page := range l.task.Pages {
		if !slices.Contains(pages, page) {
			pages = append(pages, page)
		}
	}
	slices.Sort(pages)
	return pages
}

func (l *loop) hasGoalCheck() bool {
	return slices.ContainsFunc(l.checks, func(check Check) bool { return check.Kind == KindGoal })
}

func (l *loop) checkout(ctx context.Context, commit, dir string) error {
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if _, err := isolatedGit(ctx, "", nil, "clone", "-q", "--no-hardlinks", "--template=",
		"--no-checkout", "--", l.task.Source, dir); err != nil {
		return err
	}
	_, err := isolatedGit(ctx, dir, nil, "checkout", "-q", "--detach", commit)
	return err
}

type checkRun struct {
	check   Check
	dir     string
	address string
	logPath string
}

func (l *loop) runCheck(ctx context.Context, run checkRun) (passed bool, detail string, err error) {
	env := []string{"DEVSY_URL=" + run.address, "DEVSY_GOAL=" + l.task.Goal}
	var res result
	if run.check.Stage == StageTest {
		res, err = l.projectShell(
			ctx,
			command{dir: run.dir, run: run.check.Run, logPath: run.logPath, timeout: checkTimeout},
		)
	} else {
		res, err = runShell(ctx, command{
			dir:     l.neutralDir(),
			env:     env,
			run:     run.check.Run,
			logPath: run.logPath,
			timeout: checkTimeout,
		})
	}
	if err != nil {
		return false, "", err
	}
	return res.Exit == 0, fmt.Sprintf("exit %d", res.Exit), nil
}

func (l *loop) neutralDir() string {
	dir := filepath.Join(l.work, checksFolder)
	_ = os.MkdirAll(dir, 0o750)
	return dir
}

func (l *loop) build(ctx context.Context, dir, logPath string) (ok bool, detail string, err error) {
	res, err := l.projectShell(
		ctx,
		command{dir: dir, run: l.contract.Build, logPath: logPath, timeout: commandTimeout},
	)
	if err != nil {
		return false, "", err
	}
	if res.Exit != 0 {
		return false, fmt.Sprintf("build exited %d: %s", res.Exit, res.lastLine()), nil
	}
	detail = l.output(dir).problem()
	return detail == "", detail, nil
}

func attemptFolder(number int) string {
	if number == 0 {
		return baselineFolder
	}
	return fmt.Sprintf("attempt-%d", number)
}

func shotName(page string) string {
	name := strings.Trim(strings.ReplaceAll(page, "/", "_"), "_")
	if name == "" {
		return "home"
	}
	return name
}

func (l *loop) shotPath(attempt int, page, viewport string) string {
	return filepath.Join(
		l.dir,
		attemptFolder(attempt),
		"pictures",
		shotName(page)+"."+viewport+".png",
	)
}

func (l *loop) viewports() []string {
	if len(l.contract.Viewports) > 0 {
		return l.contract.Viewports
	}
	return []string{"1280x1400", "390x844", "1280x6000", "390x8000"}
}

func (l *loop) deploys() bool { return l.contract.Build != "" }

func (l *loop) writerName() string {
	if l.task.AgentName != "" {
		return l.task.AgentName
	}
	return "agent"
}

func (l *loop) hasPlanner() bool {
	return l.task.Plan != nil || l.task.Planner != "" ||
		(l.task.PlannerName != "" && l.task.Workspace != nil)
}

func (l *loop) unprovable() error {
	return ask(
		"nothing says how to tell that the goal was met: there is no goal check and no page that should change",
		"What should be true, or look different, when this goal is done?",
	)
}

func (l *loop) attemptRef(number int) string {
	return fmt.Sprintf("refs/devsy/goals/%s/attempt-%d", l.task.ID, number)
}

func (l *loop) agentsDiffer() error {
	writer := l.writerName()
	if l.task.Reviewer != "" && (l.task.ReviewerName == "" || l.task.ReviewerName == writer) {
		return ask(
			"the reviewer is the same agent that writes the change, so its approval would not count",
			"Name a different agent as reviewer, or run without one?",
		)
	}
	if l.task.Plan == nil && l.hasPlanner() &&
		(l.task.PlannerName == "" || l.task.PlannerName == writer) {
		return ask(
			"the planner is the same agent that writes the change, so it would be writing its own exam",
			"Name a different agent as planner, or give the checks yourself?",
		)
	}
	return nil
}

func (l *loop) openTarget() error {
	if l.deploys() {
		browser, err := findBrowser()
		if err != nil {
			return err
		}
		l.browser = browser
	}
	if l.contract.Deploy != nil {
		l.target = &commandTarget{
			commands:  *l.contract.Deploy,
			workDir:   l.dir,
			outputDir: l.work,
			logDir:    filepath.Join(l.dir, "deploy"),
		}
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
	return nil
}

func (l *loop) readContract(ctx context.Context) error {
	if err := l.agentsDiffer(); err != nil {
		return err
	}
	contract, err := loadContract(ctx, l.task.Source, l.record.BaseCommit)
	if err != nil {
		return err
	}
	if err := l.requireHostTrust(hostCommands(contract)); err != nil {
		return err
	}
	l.contract = contract
	l.mergeChecks()
	l.setLimits()
	if !l.hasGoalCheck() && len(l.task.Pages) == 0 && !l.hasPlanner() {
		return l.unprovable()
	}
	return l.validate()
}

func (l *loop) run(ctx context.Context) error {
	if err := l.readContract(ctx); err != nil {
		return err
	}
	if err := l.openTarget(); err != nil {
		return err
	}
	defer l.cleanup(context.WithoutCancel(ctx))
	for _, step := range []func(context.Context) error{l.baseline, l.plan, l.baselineChecks, l.attempts} {
		if err := step(ctx); err != nil {
			return err
		}
	}
	return nil
}

func (l *loop) attempts(ctx context.Context) error {
	feedback := l.task.Feedback
	for number := 1; number <= l.task.MaxAttempts; number++ {
		if err := l.withinLimits(); err != nil {
			return err
		}
		l.record.Attempts = number
		ok, failures, err := l.attempt(ctx, number, feedback)
		if err != nil {
			return err
		}
		if ok {
			return l.deliver(ctx, l.record.AttemptLog[len(l.record.AttemptLog)-1])
		}
		feedback = strings.TrimSpace(
			fmt.Sprintf("%s\nAttempt %d was rejected:\n%s", l.task.Feedback, number, failures),
		)
		path := filepath.Join(l.dir, attemptFolder(number), "feedback.txt")
		if err := writeEvidence(path, []byte(feedback+"\n")); err != nil {
			return err
		}
	}
	if name := l.doubtfulCheck(); name != "" {
		return ask(
			fmt.Sprintf(
				"every attempt failed only the planner's check %q while the tests, the pictures and every other "+
					"check passed, so the check itself may be wrong",
				name,
			),
			"Is that check right? If not, run again with your own checks, or with another planner.",
		)
	}
	return reject(fmt.Sprintf(
		"no attempt passed every check in %d tries; the last one failed on:\n%s",
		l.task.MaxAttempts,
		feedback,
	))
}

func (l *loop) doubtfulCheck() string {
	name := ""
	for _, attempt := range l.record.AttemptLog {
		if len(attempt.Failed) == 0 {
			return ""
		}
		for _, failed := range attempt.Failed {
			if !l.planned[failed] {
				return ""
			}
			name = failed
		}
	}
	return name
}

func (l *loop) cleanup(ctx context.Context) {
	l.deleteWorkspaces(ctx)
	for number := 1; number <= l.record.Attempts; number++ {
		_, _ = git(ctx, l.task.Source, gitUpdateRef, "-d", l.attemptRef(number))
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

func (l *loop) approved(files []string) bool {
	answer := strings.Fields(l.task.Answer)
	if len(answer) == 0 || answer[0] != "approve" {
		return false
	}
	for _, file := range files {
		if !slices.Contains(answer[1:], file) {
			return false
		}
	}
	return true
}

func changedLines(patch string) int {
	count := 0
	inHunk := false
	for line := range strings.SplitSeq(patch, "\n") {
		switch {
		case strings.HasPrefix(line, "@@"):
			inHunk = true
		case strings.HasPrefix(line, "diff --git "):
			inHunk = false
		case inHunk && (strings.HasPrefix(line, "+") || strings.HasPrefix(line, "-")):
			count++
		}
	}
	return count
}

func linkDetail(pages int, broken []string) string {
	if len(broken) == 0 {
		return fmt.Sprintf("%d addresses", pages)
	}
	return "broken: " + strings.Join(broken, ", ")
}
