package goal

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

func (l *loop) baseline(ctx context.Context) error {
	l.baseDir = filepath.Join(l.work, "base")
	if err := l.checkout(ctx, l.record.BaseCommit, l.baseDir); err != nil {
		return err
	}
	if err := l.baseBuilds(ctx); err != nil {
		return err
	}
	return l.basePassesTests(ctx)
}

func (l *loop) baseBuilds(ctx context.Context) error {
	if !l.deploys() {
		return nil
	}
	buildLog := filepath.Join(l.dir, baselineFolder, "build.log")
	ok, detail, err := l.build(ctx, l.baseDir, buildLog)
	if err != nil {
		return err
	}
	if !l.gate(finding{0, "base builds", CheckerHost, ok, detail}, buildLog) {
		return ask(
			"the base does not build, so a failure could not be blamed on the change",
			"Fix the base first, or name another base?",
		)
	}
	address, err := l.target.Preview(
		ctx,
		l.task.ID+"-base",
		l.output(l.baseDir),
	)
	if err != nil {
		return fmt.Errorf("deploy the base: %w", err)
	}
	l.baseURL = address
	return nil
}

func (l *loop) basePassesTests(ctx context.Context) error {
	if l.contract.Test == "" {
		return nil
	}
	testLog := filepath.Join(l.dir, baselineFolder, "test.log")
	res, err := l.projectShell(ctx, command{
		dir: l.baseDir, run: l.contract.Test, logPath: testLog, timeout: commandTimeout,
	})
	if err != nil {
		return err
	}
	passed := finding{
		0,
		"base passes its tests",
		CheckerHost,
		res.Exit == 0,
		fmt.Sprintf("exit %d", res.Exit),
	}
	if !l.gate(passed, testLog) {
		return ask(
			"the base already fails its own tests",
			"Fix the base first, or accept the failing tests as known?",
		)
	}
	return nil
}

func (l *loop) runPlanner(ctx context.Context, logPath string) (result, error) {
	if !l.agentsOnHost() {
		return l.planInWorkspace(ctx, logPath)
	}
	env := []string{
		"DEVSY_GOAL=" + l.task.Goal,
		"DEVSY_URL=" + l.baseURL,
		"DEVSY_SOURCE_DIR=" + l.baseDir,
	}
	return l.planOnHost(ctx, env, logPath)
}

func parsePlan(res result) (Plan, bool) {
	var plan Plan
	start := strings.Index(res.Output, "{")
	if res.Exit != 0 || start < 0 || json.Unmarshal([]byte(res.Output[start:]), &plan) != nil {
		return plan, false
	}
	return plan, true
}

func (l *loop) adopt(plan Plan) {
	l.planned = map[string]bool{}
	for _, check := range plan.Checks {
		l.planned[check.Name] = true
		check.Kind = KindGoal
		l.checks = append(l.checks, withDefaults(check, KindGoal))
	}
	for _, page := range plan.Pages {
		if !slices.Contains(l.task.Pages, page) {
			l.task.Pages = append(l.task.Pages, page)
		}
	}
}

func (l *loop) plan(ctx context.Context) error {
	switch {
	case l.task.Plan != nil:
		l.adopt(*l.task.Plan)
	case l.hasPlanner():
		if err := l.askPlanner(ctx); err != nil {
			return err
		}
	}
	if !l.hasGoalCheck() && len(l.task.Pages) == 0 {
		return l.unprovable()
	}
	return l.validate()
}

func (l *loop) askPlanner(ctx context.Context) error {
	logPath := filepath.Join(l.dir, baselineFolder, "planner.log")
	if err := l.withinLimits(); err != nil {
		return err
	}
	res, err := l.runPlanner(ctx, logPath)
	if err != nil {
		return err
	}
	limit := l.countAgentRun(logPath, l.task.Planner)
	checker := "planner " + l.task.PlannerName
	plan, ok := parsePlan(res)
	if !ok {
		l.gate(
			finding{
				0,
				"the goal is turned into checks",
				checker,
				false,
				fmt.Sprintf("exit %d", res.Exit),
			},
			logPath,
		)
		return ask(
			"the planner could not turn the goal into checks: "+res.lastLine(),
			"What should be true when this goal is done?",
		)
	}
	if err := l.requireHostTrust(liveCommands(plan.Checks)); err != nil {
		return err
	}
	if err := l.savePlan(plan, checker); err != nil {
		return err
	}
	return limit
}

func (l *loop) savePlan(plan Plan, checker string) error {
	raw, err := json.MarshalIndent(plan, "", "  ")
	if err != nil {
		return err
	}
	planPath := filepath.Join(l.dir, baselineFolder, "plan.json")
	if err := writeEvidence(planPath, append(raw, '\n')); err != nil {
		return err
	}
	l.adopt(plan)
	detail := fmt.Sprintf(
		"%d checks, %d pages that should change",
		len(plan.Checks),
		len(plan.Pages),
	)
	l.gate(
		finding{
			0,
			"the goal is turned into checks",
			checker,
			len(plan.Checks)+len(plan.Pages) > 0,
			detail,
		},
		planPath,
		filepath.Join(l.dir, baselineFolder, "planner.log"),
	)
	return nil
}

func (l *loop) needsRunningVersion() error {
	if l.deploys() {
		return nil
	}
	for _, check := range l.checks {
		if check.Stage == StageLive {
			return ask(
				fmt.Sprintf(
					"the check %q needs a running version, but this project's contract has no build to deploy",
					check.Name,
				),
				"Mark the check as stage test, or add build and output to "+contractFile+"?",
			)
		}
	}
	if len(l.task.Pages) > 0 {
		return ask(
			"the task names pages that should change, but this project has nothing to deploy and photograph",
			"Drop the pages, or add build and output to "+contractFile+"?",
		)
	}
	return nil
}

type baseTally struct {
	demoted string
	proving int
}

func (l *loop) judgeOnBase(ctx context.Context, index int, tally *baseTally) error {
	check := l.checks[index]
	logPath := filepath.Join(l.dir, baselineFolder, checksFolder, check.Name+".log")
	passed, detail, err := l.runCheck(
		ctx,
		checkRun{check: check, dir: l.baseDir, address: l.baseURL, logPath: logPath},
	)
	if err != nil {
		return err
	}
	if check.Kind == KindGoal && passed && l.planned[check.Name] {
		l.checks[index].Kind = KindGuard
		tally.demoted = check.Name
		name := "planner's check already holds, kept as a guard: " + check.Name
		l.gate(finding{0, name, CheckerHost, true, detail}, logPath)
		return nil
	}
	return l.holdsOnBase(check, tally, finding{passed: passed, detail: detail}, logPath)
}

func (l *loop) holdsOnBase(check Check, tally *baseTally, seen finding, logPath string) error {
	passed, detail := seen.passed, seen.detail
	switch check.Kind {
	case KindGoal:
		tally.proving++
		name := "goal check fails before the change: " + check.Name
		if !l.gate(finding{0, name, CheckerHost, !passed, detail}, logPath) {
			return ask(
				fmt.Sprintf(
					"the check %q already passes before any change, so it cannot prove the goal was met",
					check.Name,
				),
				"Is the goal already done, or should the check be stricter?",
			)
		}
	default:
		name := "guard holds before the change: " + check.Name
		if !l.gate(finding{0, name, CheckerHost, passed, detail}, logPath) {
			return ask(
				fmt.Sprintf(
					"the guard %q already fails on the base, so the change could not be judged by it",
					check.Name,
				),
				"Fix the base first, or drop this guard?",
			)
		}
	}
	return nil
}

func (l *loop) baselineChecks(ctx context.Context) error {
	if err := l.needsRunningVersion(); err != nil {
		return err
	}
	var tally baseTally
	for index := range l.checks {
		if err := l.judgeOnBase(ctx, index, &tally); err != nil {
			return err
		}
	}
	if tally.demoted != "" && tally.proving == 0 {
		return ask(
			fmt.Sprintf(
				"every check the planner wrote already passes before any change (for example %q), "+
					"so nothing can prove the goal was met", tally.demoted),
			"Is the goal already done, or should the checks be stricter?",
		)
	}
	if !l.deploys() {
		return nil
	}
	return l.baseSite(ctx)
}

func (l *loop) pagesOnBase(ctx context.Context) []string {
	var existing []string
	for _, page := range l.allPages() {
		if slices.Contains(l.contract.Pages, page) || l.onBase(ctx, page) {
			existing = append(existing, page)
		}
	}
	return existing
}

func (l *loop) baseSite(ctx context.Context) error {
	pages, broken := crawl(ctx, l.baseURL, l.pagesOnBase(ctx))
	if !l.gate(
		finding{
			0,
			"links resolve before the change",
			CheckerHost,
			len(broken) == 0,
			linkDetail(pages, broken),
		},
	) {
		return ask(
			"the base already has broken links: "+strings.Join(broken, ", "),
			"Fix the base first?",
		)
	}
	return l.basePictures(ctx)
}

func (l *loop) rememberText(ctx context.Context, page string) {
	status, body, err := fetch(ctx, l.baseURL+page)
	if err != nil || status != http.StatusOK {
		return
	}
	_, again, err := fetch(ctx, l.baseURL+page)
	if err == nil && pageText(again) == pageText(body) {
		l.baseText[page] = pageText(body)
	}
}

func copyFile(from, to string) error {
	data, err := os.ReadFile(from) //nolint:gosec // a picture this package took
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o750); err != nil {
		return err
	}
	part, err := os.CreateTemp(filepath.Dir(to), "part-")
	if err != nil {
		return err
	}
	_ = part.Close()
	if err := writeEvidence(part.Name(), data); err != nil {
		return err
	}
	return os.Rename(part.Name(), to)
}

func (l *loop) keptPair(ctx context.Context, viewport string, pair []string) ([]string, error) {
	if l.pictureCache == "" {
		return nil, nil
	}
	tree, err := git(ctx, l.task.Source, "rev-parse", l.record.BaseCommit+"^{tree}")
	if err != nil {
		return nil, err
	}
	var kept []string
	for _, path := range pair {
		kept = append(kept, filepath.Join(l.pictureCache, tree, viewport, filepath.Base(path)))
	}
	return kept, nil
}

func (l *loop) basePair(ctx context.Context, page, viewport string, pair []string) error {
	kept, err := l.keptPair(ctx, viewport, pair)
	if err != nil {
		return err
	}
	if len(kept) == len(pair) && copyFile(kept[0], pair[0]) == nil &&
		copyFile(kept[1], pair[1]) == nil {
		return nil
	}
	for index, path := range pair {
		if err := l.photograph(ctx, l.baseURL+page, path, viewport); err != nil {
			return err
		}
		if index < len(kept) {
			_ = copyFile(path, kept[index])
		}
	}
	return nil
}

func (l *loop) basePicture(ctx context.Context, page, viewport string) (string, error) {
	out := l.shotPath(0, page, viewport)
	again := strings.TrimSuffix(out, ".png") + ".again.png"
	if err := l.basePair(ctx, page, viewport, []string{out, again}); err != nil {
		return "", err
	}
	diff, err := comparePictures(out, again, strings.TrimSuffix(out, ".png")+".noise.png")
	if err != nil {
		return "", err
	}
	l.noise[page+"@"+viewport] = diff.Changed
	if diff.Changed <= maxNoise {
		return out, nil
	}
	detail := fmt.Sprintf(
		"two pictures of the unchanged page differ by %.2f%%",
		diff.Changed*percent,
	)
	l.gate(
		finding{0, "page is steady enough to compare: " + page, CheckerHost, false, detail},
		out,
		again,
	)
	return "", ask(
		fmt.Sprintf(
			"the page %s looks different each time it loads, so a picture cannot show whether a change broke it",
			page,
		),
		"Drop "+page+" from the pictures, or make it steady (fixed dates, no animation)?",
	)
}

func (l *loop) onBase(ctx context.Context, page string) bool {
	status, _, err := fetch(ctx, l.baseURL+page)
	return err == nil && status == http.StatusOK
}

func (l *loop) basePictures(ctx context.Context) error {
	var shots []string
	l.noise = map[string]float64{}
	l.baseText = map[string]string{}
	for _, page := range l.pagesOnBase(ctx) {
		l.rememberText(ctx, page)
		for _, viewport := range l.viewports() {
			out, err := l.basePicture(ctx, page, viewport)
			if err != nil {
				return err
			}
			shots = append(shots, out)
		}
	}
	detail := fmt.Sprintf("%d pictures (%s), each taken twice to measure noise",
		len(shots), strings.Join(l.viewports(), " and "))
	l.gate(finding{0, "before pictures taken", CheckerHost, true, detail}, shots...)
	return nil
}
