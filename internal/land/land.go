package land

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/batch"
	"github.com/gofrs/flock"
)

const (
	Added         = "added"
	AlreadyAdded  = "already_added"
	Conflict      = "conflict"
	FailsCombined = "fails_combined"
	Unstable      = "checks_unstable"
	Refused       = "refused"

	recheckValid = 5 * time.Minute
)

type Request struct {
	Repo          string           `json:"repo"`
	Onto          string           `json:"onto"`
	Result        string           `json:"result"`
	Task          string           `json:"task,omitempty"`
	Goal          string           `json:"goal,omitempty"`
	From          string           `json:"from,omitempty"`
	Checks        []Check          `json:"checks,omitempty"`
	Workspaces    batch.Workspaces `json:"-"`
	AllowContract bool             `json:"allowContractChange,omitempty"`
	Wait          time.Duration    `json:"-"`
	Turn          time.Duration    `json:"-"`
	Timeout       time.Duration    `json:"-"`
	Fresh         bool             `json:"-"`
	Trust         bool             `json:"-"`
	Remove        bool             `json:"-"`
}

type Landing struct {
	Task   string    `json:"task,omitempty"`
	Goal   string    `json:"goal,omitempty"`
	Result string    `json:"result"`
	Tip    string    `json:"tip"`
	Files  []string  `json:"files,omitempty"`
	At     time.Time `json:"at"`
}

type Record struct {
	Outcome  string    `json:"outcome"`
	Onto     string    `json:"onto"`
	Tip      string    `json:"tip,omitempty"`
	Previous string    `json:"previousTip,omitempty"`
	Result   string    `json:"result,omitempty"`
	Base     string    `json:"base,omitempty"`
	Task     string    `json:"task,omitempty"`
	Reason   string    `json:"reason,omitempty"`
	Files    []string  `json:"files,omitempty"`
	Check    string    `json:"check,omitempty"`
	Output   string    `json:"output,omitempty"`
	Since    []Landing `json:"addedSinceYourBase,omitempty"`
	Advice   string    `json:"advice,omitempty"`
	Evidence []string  `json:"evidence,omitempty"`
}

type landTurn struct {
	Task  string    `json:"task"`
	Until time.Time `json:"until,omitempty"`
}

type landLog struct {
	Verified   string     `json:"verified,omitempty"`
	VerifiedAt time.Time  `json:"verifiedAt,omitempty"`
	Turns      []landTurn `json:"turns,omitempty"`
	Setup      string     `json:"setup,omitempty"`
}

type lander struct {
	req      Request
	dir      string
	scratch  string
	copy     string
	log      landLog
	record   Record
	ctx      context.Context
	ready    bool
	exported string
	broken   error
	moved    bool
	lock     *flock.Flock
}

type Item struct {
	Result string `json:"result"`
	Task   string `json:"task,omitempty"`
	Goal   string `json:"goal,omitempty"`
}

func Add(ctx context.Context, req Request) (Record, error) {
	records, err := AddMany(ctx, req, []Item{{Result: req.Result, Task: req.Task, Goal: req.Goal}})
	if err != nil {
		return Record{}, err
	}
	return records[0], nil
}

func AddMany(ctx context.Context, req Request, items []Item) ([]Record, error) {
	if len(items) == 0 {
		return nil, errors.New("no result to add")
	}
	if len(items) > 1 {
		req.Task = ""
	}
	l, refused, err := acquire(ctx, req)
	if err != nil {
		return nil, err
	}
	if l == nil {
		records := make([]Record, len(items))
		for i, item := range items {
			records[i] = refused
			records[i].Task = item.Task
		}
		return records, nil
	}
	defer func() { _ = l.lock.Unlock() }()
	defer l.close()
	if req.Remove {
		l.removeWorkspace(ctx)
		l.log.Setup = ""
		_ = l.saveLog()
		return []Record{l.answer(Refused, "the kept workspace was removed; nothing was added", "")}, nil
	}
	return l.many(ctx, items)
}

func (l *lander) use(item Item) {
	l.req.Result, l.req.Task, l.req.Goal = item.Result, item.Task, item.Goal
	l.record = Record{Onto: l.req.Onto, Task: item.Task}
}

func (l *lander) one(ctx context.Context, item Item) (Record, error) {
	l.use(item)
	record, err := l.land(ctx)
	if err == nil && l.moved {
		l.moved = false
		l.use(item)
		record, err = l.land(ctx)
	}
	if err == nil {
		l.keepTurn(record.Outcome)
	}
	return record, err
}

func (l *lander) many(ctx context.Context, items []Item) ([]Record, error) {
	if len(items) == 1 {
		record, err := l.one(ctx, items[0])
		return []Record{record}, err
	}
	records, done, err := l.together(ctx, items)
	if err != nil || done {
		return records, err
	}
	half := len(items) / 2
	first, err := l.many(ctx, items[:half])
	if err != nil {
		return nil, err
	}
	second, err := l.many(ctx, items[half:])
	if err != nil {
		return nil, err
	}
	return append(first, second...), nil
}

func (l *lander) checkedOut(ref string) bool {
	worktrees, _ := git(l.req.Repo, "worktree", "list", "--porcelain")
	return slices.Contains(strings.Split(worktrees, "\n"), "branch "+ref)
}

func (l *lander) fitsBatch(tip, commit string) bool {
	base, err := git(l.req.Repo, "merge-base", tip, commit)
	if err != nil || base == commit {
		return false
	}
	changed, _ := git(l.req.Repo, "diff", "--name-only", base, commit)
	touchesChecks := slices.ContainsFunc(strings.Split(changed, "\n"), func(f string) bool { return strings.HasPrefix(f, ".devsy/") })
	return l.req.AllowContract || !touchesChecks
}

func (l *lander) together(ctx context.Context, items []Item) ([]Record, bool, error) {
	repo, ref := l.req.Repo, "refs/heads/"+l.req.Onto
	tip, err := git(repo, "rev-parse", "--verify", "-q", ref)
	if err != nil || l.checkedOut(ref) {
		return nil, false, nil
	}
	checks, err := l.checks(tip)
	if err != nil || len(checks) == 0 {
		return nil, false, nil
	}
	commits := make([]string, len(items))
	for i, item := range items {
		if commits[i], err = git(repo, "rev-parse", "--verify", item.Result+"^{commit}"); err != nil {
			return nil, false, nil
		}
	}
	if err := l.prepare(tip, commits...); err != nil {
		return nil, false, err
	}
	var merged, alone []int
	for i, item := range items {
		l.use(item)
		if l.fitsBatch(tip, commits[i]) && len(l.merge(commits[i])) == 0 {
			merged = append(merged, i)
		} else {
			alone = append(alone, i)
		}
	}
	if len(merged) < 2 {
		return nil, false, nil
	}
	if err := l.export("HEAD"); err != nil {
		return nil, false, err
	}
	l.record = Record{}
	_, _, ok := l.runChecks(ctx, checks, fmt.Sprintf("together-%d", len(merged)))
	if ctx.Err() != nil {
		return nil, false, ctx.Err()
	}
	evidence := l.record.Evidence
	if l.broken != nil {
		return nil, false, l.broken
	}
	if !ok {
		return nil, false, nil
	}
	candidate, err := git(l.scratch, "rev-parse", "HEAD")
	if err != nil {
		return nil, false, err
	}
	if _, err := git(l.scratch, "push", "-q", "-f", "origin", candidate+":refs/devsy/land/candidate"); err != nil {
		return nil, false, err
	}
	if _, err := git(repo, "update-ref", ref, candidate, tip); err != nil {
		return nil, false, nil
	}
	records := make([]Record, len(items))
	for _, i := range merged {
		l.use(items[i])
		l.keepTurn(Added)
		records[i] = Record{
			Outcome: Added, Onto: l.req.Onto, Tip: candidate, Previous: tip, Result: commits[i], Task: items[i].Task,
			Advice: "Start further work from " + l.req.Onto + ".", Evidence: evidence,
		}
	}
	for _, i := range alone {
		if records[i], err = l.one(ctx, items[i]); err != nil {
			return nil, false, err
		}
	}
	return records, true, nil
}

func acquire(ctx context.Context, req Request) (*lander, Record, error) {
	common, err := git(req.Repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return nil, Record{}, err
	}
	l := &lander{req: req, record: Record{Onto: req.Onto, Task: req.Task}}
	l.dir = filepath.Join(common, "devsy-land", strings.ReplaceAll(req.Onto, "/", "__"))
	l.scratch = filepath.Join(l.dir, "merge")
	l.copy = filepath.Join(l.dir, "checks")
	if err := os.MkdirAll(filepath.Join(l.dir, "logs"), 0o755); err != nil {
		return nil, Record{}, err
	}
	lock := flock.New(filepath.Join(l.dir, "lock"))
	deadline := time.Now().Add(max(req.Wait, time.Second))
	for {
		waitCtx, cancel := context.WithDeadline(ctx, deadline)
		locked, err := lock.TryLockContext(waitCtx, 100*time.Millisecond)
		cancel()
		if err != nil || !locked {
			return nil, l.answer(Refused, "another result is being added to "+req.Onto+" and did not finish in time",
				"Hand the result in again."), nil
		}
		l.log = landLog{}
		if raw, readErr := os.ReadFile(filepath.Join(l.dir, "state.json")); readErr == nil {
			_ = json.Unmarshal(raw, &l.log)
		}
		ahead := l.turnAhead()
		if ahead == "" {
			break
		}
		_ = lock.Unlock()
		if time.Now().After(deadline) {
			return nil, l.answer(Refused, ahead+" was sent back and has the next turn on "+req.Onto+", and did not come back in time",
				"Hand the result in again."), nil
		}
		select {
		case <-ctx.Done():
			return nil, Record{}, ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	l.lock = lock
	l.ctx = ctx
	return l, Record{}, nil
}

func (l *lander) turnAhead() string {
	changed := false
	for len(l.log.Turns) > 0 {
		head := &l.log.Turns[0]
		if head.Until.IsZero() {
			head.Until = time.Now().Add(l.req.Turn)
			changed = true
		}
		if time.Now().Before(head.Until) {
			break
		}
		l.log.Turns = l.log.Turns[1:]
		changed = true
	}
	if changed {
		_ = l.saveLog()
	}
	if len(l.log.Turns) == 0 || l.req.Task == "" || l.log.Turns[0].Task == l.req.Task {
		return ""
	}
	if l.req.Turn <= 0 {
		return ""
	}
	return l.log.Turns[0].Task
}

func (l *lander) keepTurn(outcome string) {
	task := l.req.Task
	if task == "" || l.req.Turn <= 0 {
		return
	}
	has := slices.ContainsFunc(l.log.Turns, func(turn landTurn) bool { return turn.Task == task })
	switch outcome {
	case Conflict, FailsCombined:
		if !has {
			l.log.Turns = append(l.log.Turns, landTurn{Task: task})
		} else if l.log.Turns[0].Task == task {
			l.log.Turns[0].Until = time.Now().Add(l.req.Turn)
		}
	default:
		l.log.Turns = slices.DeleteFunc(l.log.Turns, func(turn landTurn) bool { return turn.Task == task })
	}
	_ = l.saveLog()
}

func (l *lander) answer(outcome, reason, advice string) Record {
	l.record.Outcome = outcome
	l.record.Reason = reason
	l.record.Advice = advice
	return l.record
}

func (l *lander) close() {
	if l.req.Fresh {
		l.removeWorkspace(context.WithoutCancel(l.ctx))
		l.log.Setup = ""
		_ = l.saveLog()
	}
	refs, _ := git(l.req.Repo, "for-each-ref", "--format=%(refname)", "refs/devsy/land/")
	for _, name := range strings.Fields(refs) {
		_, _ = git(l.req.Repo, "update-ref", "-d", name)
	}
}

func (l *lander) saveLog() error {
	raw, err := json.MarshalIndent(l.log, "", "  ")
	if err != nil {
		return err
	}
	file := filepath.Join(l.dir, "state.json")
	if err := os.WriteFile(file+".tmp", raw, 0o644); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}

func (l *lander) land(ctx context.Context) (Record, error) {
	req := l.req
	ref := "refs/heads/" + req.Onto
	tip, err := git(req.Repo, "rev-parse", "--verify", "-q", ref)
	if err != nil {
		if req.From == "" {
			return l.answer(Refused, "branch "+req.Onto+" does not exist", "Name an existing branch, or pass the commit to start it from."), nil
		}
		if tip, err = git(req.Repo, "rev-parse", "--verify", req.From+"^{commit}"); err != nil {
			return Record{}, err
		}
		if _, err = git(req.Repo, "update-ref", ref, tip, ""); err != nil {
			return Record{}, err
		}
	}
	l.record.Tip = tip
	if l.checkedOut(ref) {
		return l.answer(Refused, "branch "+req.Onto+" is checked out in a working folder, and moving it would make that folder look changed",
			"Use a shared branch that nobody has checked out."), nil
	}
	result, err := git(req.Repo, "rev-parse", "--verify", req.Result+"^{commit}")
	if err != nil {
		return l.answer(Refused, "cannot find the result "+req.Result, "Pass a branch or commit of this repository."), nil
	}
	l.record.Result = result
	base, err := git(req.Repo, "merge-base", tip, result)
	if err != nil {
		return l.answer(Refused, "the result shares no history with "+req.Onto, "Start the work from "+req.Onto+"."), nil
	}
	l.record.Base = base
	if base == result {
		return l.answer(AlreadyAdded, "", ""), nil
	}
	l.record.Since = l.since(base, tip)
	checks, err := l.checks(tip)
	if err != nil || len(checks) == 0 {
		return l.answer(Refused, "the project names no checks", "Pass checks, or add .devsy/delivery.json with a test command to "+req.Onto+"."), nil
	}
	changed, _ := git(req.Repo, "diff", "--name-only", base, result)
	files := strings.Split(changed, "\n")
	if !req.AllowContract && slices.ContainsFunc(files, func(f string) bool { return strings.HasPrefix(f, ".devsy/") }) {
		return l.answer(Refused, "the result changes the project's own checks in .devsy/", "Leave .devsy/ as it is; a person changes the checks."), nil
	}
	if err := l.prepare(tip, result); err != nil {
		return Record{}, err
	}
	if conflicted := l.merge(result); len(conflicted) > 0 {
		l.record.Files = conflicted
		who := l.whoTouched(conflicted)
		return l.answer(Conflict,
			fmt.Sprintf("%s changed on %s since your base%s", strings.Join(conflicted, ", "), req.Onto, who),
			fmt.Sprintf("Merge %s into your work, keep what was added there, run your checks and hand the result in again.", req.Onto)), nil
	}
	if err := l.export("HEAD"); err != nil {
		return Record{}, err
	}
	failed, out, ok := l.runChecks(ctx, checks, short(result))
	if ctx.Err() != nil {
		return Record{}, ctx.Err()
	}
	if l.broken != nil {
		return Record{}, l.broken
	}
	if !ok {
		record := l.failed(ctx, tip, failed, out)
		return record, l.broken
	}
	return l.publish(tip)
}

func (l *lander) checks(tip string) ([]Check, error) {
	if len(l.req.Checks) > 0 {
		return l.req.Checks, nil
	}
	raw, err := git(l.req.Repo, "show", tip+":.devsy/delivery.json")
	if err != nil {
		return nil, err
	}
	var contract struct {
		Test   string  `json:"test"`
		Checks []Check `json:"checks"`
	}
	if err := json.Unmarshal([]byte(raw), &contract); err != nil {
		return nil, err
	}
	var checks []Check
	if contract.Test != "" {
		checks = append(checks, Check{Name: "test", Run: contract.Test})
	}
	for _, check := range contract.Checks {
		if check.Stage != "live" {
			checks = append(checks, check)
		}
	}
	return checks, nil
}

func (l *lander) since(base, tip string) []Landing {
	commits, err := git(l.req.Repo, "rev-list", "--first-parent", "--reverse", tip, "^"+base)
	if err != nil || commits == "" {
		return nil
	}
	var since []Landing
	for _, commit := range strings.Split(commits, "\n") {
		landing := Landing{Tip: commit}
		message, _ := git(l.req.Repo, "log", "-1", "--format=%B", commit)
		subject, body, _ := strings.Cut(message, "\n")
		landing.Task = strings.TrimPrefix(subject, "Add ")
		landing.Goal = strings.TrimSpace(body)
		if second, err := git(l.req.Repo, "rev-parse", "--verify", "-q", commit+"^2"); err == nil {
			landing.Result = second
		}
		if when, err := git(l.req.Repo, "log", "-1", "--format=%cI", commit); err == nil {
			landing.At, _ = time.Parse(time.RFC3339, when)
		}
		files, _ := git(l.req.Repo, "diff", "--name-only", commit+"^1", commit)
		if files != "" {
			landing.Files = strings.Split(files, "\n")
		}
		since = append(since, landing)
	}
	return since
}

func (l *lander) whoTouched(files []string) string {
	var who []string
	for _, landing := range l.record.Since {
		if slices.ContainsFunc(landing.Files, func(f string) bool { return slices.Contains(files, f) }) {
			who = append(who, landing.Task)
		}
	}
	if len(who) == 0 {
		return ""
	}
	return " (by " + strings.Join(who, ", ") + ")"
}

func (l *lander) prepare(tip string, results ...string) error {
	repo := l.req.Repo
	for i, result := range results {
		if _, err := git(repo, "update-ref", fmt.Sprintf("refs/devsy/land/result-%d", i), result); err != nil {
			return err
		}
	}
	if _, err := git(repo, "update-ref", "refs/devsy/land/tip", tip); err != nil {
		return err
	}
	if _, err := os.Stat(filepath.Join(l.scratch, ".git")); err != nil {
		_ = os.RemoveAll(l.scratch)
		top, topErr := git(repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
		if topErr != nil {
			return topErr
		}
		if _, err := git(l.dir, "clone", "-q", "--no-checkout", top, l.scratch); err != nil {
			return err
		}
	}
	_, _ = git(l.scratch, "merge", "--abort")
	if _, err := git(l.scratch, "fetch", "-q", "origin", "+refs/devsy/land/*:refs/devsy/land/*"); err != nil {
		return err
	}
	return l.reset(tip)
}

func (l *lander) reset(commit string) error {
	if _, err := git(l.scratch, "checkout", "-q", "-f", "--detach", commit); err != nil {
		return err
	}
	_, err := git(l.scratch, "clean", "-qfdx")
	return err
}

func (l *lander) merge(result string) []string {
	label := l.req.Task
	if label == "" {
		label = short(result)
	}
	if _, err := git(l.scratch, "merge", "-q", "--no-ff", "--no-edit", "-m", "Add "+label, "-m", l.req.Goal, result); err == nil {
		return nil
	}
	files, _ := git(l.scratch, "diff", "--name-only", "--diff-filter=U")
	_, _ = git(l.scratch, "merge", "--abort")
	if files == "" {
		return []string{"(the merge failed without naming a file)"}
	}
	return strings.Split(files, "\n")
}

func (l *lander) runChecks(ctx context.Context, checks []Check, label string) (Check, string, bool) {
	for _, check := range checks {
		logFile := filepath.Join(l.dir, "logs", fmt.Sprintf("%s-%s-%s.log", time.Now().UTC().Format("150405.000"), label, check.Name))
		l.record.Evidence = append(l.record.Evidence, logFile)
		out, code, err := l.run(ctx, check.Run, logFile)
		if err != nil || code != 0 {
			return check, out, false
		}
	}
	return Check{}, "", true
}

func (l *lander) failed(ctx context.Context, tip string, failed Check, out string) Record {
	l.record.Check = failed.Name
	l.record.Output = tail(out, 20)
	if _, _, ok := l.runChecks(ctx, []Check{failed}, "again-"+short(l.record.Result)); ok {
		return l.answer(Unstable,
			fmt.Sprintf("%s failed once and passed when run again on the same code, so it does not give the same answer every time", failed.Name),
			"Hand the result in again. If your result made the check unreliable, fix that first; otherwise a person should look at the check.")
	}
	if ctx.Err() != nil {
		return l.answer(Refused, "stopped while checking", "Hand the result in again.")
	}
	if l.log.Verified != tip || time.Since(l.log.VerifiedAt) > recheckValid {
		if err := l.export(tip); err == nil {
			if _, _, ok := l.runChecks(ctx, []Check{failed}, "recheck-"+short(tip)); !ok {
				return l.answer(Unstable,
					fmt.Sprintf("%s fails on %s itself, without your result", failed.Name, l.req.Onto),
					"Nothing is wrong with this result as far as Devsy can tell. A person should look at the branch or the environment; hand the result in again afterwards.")
			}
			l.log.Verified, l.log.VerifiedAt = tip, time.Now()
			_ = l.saveLog()
		}
	}
	on := "what is on " + l.req.Onto
	if len(l.record.Since) > 0 {
		names := make([]string, 0, len(l.record.Since))
		for _, landing := range l.record.Since {
			names = append(names, landing.Task)
		}
		on = strings.Join(names, ", ")
	}
	return l.answer(FailsCombined,
		fmt.Sprintf("%s passes on %s alone and fails with your result added; it meets %s there", failed.Name, l.req.Onto, on),
		fmt.Sprintf("Merge %s into your work, change it so that %s passes together with what was added since your base, and hand the result in again.", l.req.Onto, failed.Name))
}

func (l *lander) publish(tip string) (Record, error) {
	candidate, err := git(l.scratch, "rev-parse", "HEAD")
	if err != nil {
		return Record{}, err
	}
	if _, err := git(l.scratch, "push", "-q", "-f", "origin", candidate+":refs/devsy/land/candidate"); err != nil {
		return Record{}, err
	}
	if _, err := git(l.req.Repo, "update-ref", "refs/heads/"+l.req.Onto, candidate, tip); err != nil {
		l.moved = true
		return l.answer(Refused, l.req.Onto+" was moved by someone else while the checks ran, twice", "Hand the result in again."), nil
	}
	l.record.Previous = tip
	l.record.Tip = candidate
	return l.answer(Added, "", "Start further work from "+l.req.Onto+"."), nil
}

func ExitCode(outcome string) int {
	switch outcome {
	case Added, AlreadyAdded:
		return 0
	case Conflict, FailsCombined:
		return 2
	}
	return 3
}

func ParseChecks(values []string) ([]Check, error) {
	var checks []Check
	for _, value := range values {
		name, run, ok := strings.Cut(value, "=")
		if !ok || name == "" || run == "" {
			return nil, errors.New("a check is written name=command")
		}
		checks = append(checks, Check{Name: name, Run: run})
	}
	return checks, nil
}

type Check struct {
	Name  string `json:"name"`
	Run   string `json:"run"`
	Stage string `json:"stage,omitempty"`
}
