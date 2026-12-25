package main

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

	"github.com/gofrs/flock"
)

const (
	landAdded         = "added"
	landAlreadyAdded  = "already_added"
	landConflict      = "conflict"
	landFailsCombined = "fails_combined"
	landUnstable      = "checks_unstable"
	landRefused       = "refused"

	recheckValid = 5 * time.Minute
)

type LandRequest struct {
	Repo          string        `json:"repo"`
	Onto          string        `json:"onto"`
	Result        string        `json:"result"`
	Task          string        `json:"task,omitempty"`
	Goal          string        `json:"goal,omitempty"`
	From          string        `json:"from,omitempty"`
	Checks        []Check       `json:"checks,omitempty"`
	Devsy         string        `json:"devsy,omitempty"`
	AllowContract bool          `json:"allowContractChange,omitempty"`
	Wait          time.Duration `json:"-"`
}

type Landing struct {
	Task   string    `json:"task,omitempty"`
	Goal   string    `json:"goal,omitempty"`
	Result string    `json:"result"`
	Tip    string    `json:"tip"`
	Files  []string  `json:"files,omitempty"`
	At     time.Time `json:"at"`
}

type LandRecord struct {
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

type landLog struct {
	Landings   []Landing `json:"landings"`
	Verified   string    `json:"verified,omitempty"`
	VerifiedAt time.Time `json:"verifiedAt,omitempty"`
}

type lander struct {
	req     LandRequest
	dir     string
	scratch string
	log     landLog
	record  LandRecord
	space   *devsyWorkspace
}

func Land(ctx context.Context, req LandRequest) (LandRecord, error) {
	common, err := git(req.Repo, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if err != nil {
		return LandRecord{}, err
	}
	l := &lander{req: req, record: LandRecord{Onto: req.Onto, Task: req.Task}}
	l.dir = filepath.Join(common, "devsy-land", strings.ReplaceAll(req.Onto, "/", "__"))
	l.scratch = filepath.Join(l.dir, "checkout")
	if err := os.MkdirAll(filepath.Join(l.dir, "logs"), 0o755); err != nil {
		return LandRecord{}, err
	}
	lock := flock.New(filepath.Join(l.dir, "lock"))
	waitCtx, cancel := context.WithTimeout(ctx, max(req.Wait, time.Second))
	defer cancel()
	locked, err := lock.TryLockContext(waitCtx, 100*time.Millisecond)
	if err != nil || !locked {
		return l.answer(landRefused, "another result is being added to "+req.Onto+" and did not finish in time",
			"Hand the result in again."), nil
	}
	defer func() { _ = lock.Unlock() }()
	if raw, readErr := os.ReadFile(filepath.Join(l.dir, "landings.json")); readErr == nil {
		_ = json.Unmarshal(raw, &l.log)
	}
	defer l.close()
	return l.land(ctx)
}

func (l *lander) answer(outcome, reason, advice string) LandRecord {
	l.record.Outcome = outcome
	l.record.Reason = reason
	l.record.Advice = advice
	return l.record
}

func (l *lander) close() {
	if l.space != nil {
		l.space.remove()
	}
	for _, name := range []string{"result", "tip", "candidate"} {
		_, _ = git(l.req.Repo, "update-ref", "-d", "refs/devsy/land/"+name)
	}
}

func (l *lander) saveLog() error {
	raw, err := json.MarshalIndent(l.log, "", "  ")
	if err != nil {
		return err
	}
	file := filepath.Join(l.dir, "landings.json")
	if err := os.WriteFile(file+".tmp", raw, 0o644); err != nil {
		return err
	}
	return os.Rename(file+".tmp", file)
}

func (l *lander) land(ctx context.Context) (LandRecord, error) {
	req := l.req
	ref := "refs/heads/" + req.Onto
	tip, err := git(req.Repo, "rev-parse", "--verify", "-q", ref)
	if err != nil {
		if req.From == "" {
			return l.answer(landRefused, "branch "+req.Onto+" does not exist", "Name an existing branch, or pass the commit to start it from."), nil
		}
		if tip, err = git(req.Repo, "rev-parse", "--verify", req.From+"^{commit}"); err != nil {
			return LandRecord{}, err
		}
		if _, err = git(req.Repo, "update-ref", ref, tip, ""); err != nil {
			return LandRecord{}, err
		}
	}
	l.record.Tip = tip
	if worktrees, _ := git(req.Repo, "worktree", "list", "--porcelain"); slices.Contains(strings.Split(worktrees, "\n"), "branch "+ref) {
		return l.answer(landRefused, "branch "+req.Onto+" is checked out in a working folder, and moving it would make that folder look changed",
			"Use a shared branch that nobody has checked out."), nil
	}
	result, err := git(req.Repo, "rev-parse", "--verify", req.Result+"^{commit}")
	if err != nil {
		return l.answer(landRefused, "cannot find the result "+req.Result, "Pass a branch or commit of this repository."), nil
	}
	l.record.Result = result
	base, err := git(req.Repo, "merge-base", tip, result)
	if err != nil {
		return l.answer(landRefused, "the result shares no history with "+req.Onto, "Start the work from "+req.Onto+"."), nil
	}
	l.record.Base = base
	if base == result {
		return l.answer(landAlreadyAdded, "", ""), nil
	}
	l.record.Since = l.since(base)
	checks, err := l.checks(tip)
	if err != nil || len(checks) == 0 {
		return l.answer(landRefused, "the project names no checks", "Pass checks, or add .devsy/delivery.json with a test command to "+req.Onto+"."), nil
	}
	changed, _ := git(req.Repo, "diff", "--name-only", base, result)
	files := strings.Split(changed, "\n")
	if !req.AllowContract && slices.ContainsFunc(files, func(f string) bool { return strings.HasPrefix(f, ".devsy/") }) {
		return l.answer(landRefused, "the result changes the project's own checks in .devsy/", "Leave .devsy/ as it is; a person changes the checks."), nil
	}
	if err := l.prepare(tip, result); err != nil {
		return LandRecord{}, err
	}
	if conflicted := l.merge(result); len(conflicted) > 0 {
		l.record.Files = conflicted
		who := l.whoTouched(conflicted)
		return l.answer(landConflict,
			fmt.Sprintf("%s changed on %s since your base%s", strings.Join(conflicted, ", "), req.Onto, who),
			fmt.Sprintf("Merge %s into your work, keep what was added there, run your checks and hand the result in again.", req.Onto)), nil
	}
	failed, out, ok := l.runChecks(ctx, checks, short(result))
	if ctx.Err() != nil {
		return LandRecord{}, ctx.Err()
	}
	if !ok {
		return l.failed(ctx, tip, failed, out), nil
	}
	return l.publish(tip, result, files)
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

func (l *lander) since(base string) []Landing {
	var since []Landing
	for _, landing := range l.log.Landings {
		if _, err := git(l.req.Repo, "merge-base", "--is-ancestor", landing.Tip, base); err != nil {
			since = append(since, landing)
		}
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

func (l *lander) prepare(tip, result string) error {
	repo := l.req.Repo
	if _, err := git(repo, "update-ref", "refs/devsy/land/result", result); err != nil {
		return err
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
	if _, err := git(l.scratch, "merge", "-q", "--no-ff", "--no-edit", "-m", "Add "+label, result); err == nil {
		return nil
	}
	files, _ := git(l.scratch, "diff", "--name-only", "--diff-filter=U")
	_, _ = git(l.scratch, "merge", "--abort")
	if files == "" {
		return []string{"(the merge failed without naming a file)"}
	}
	return strings.Split(files, "\n")
}

func (l *lander) run(ctx context.Context, command, logFile string) (string, int, error) {
	if l.req.Devsy == "" {
		return runShell(ctx, l.scratch, command, nil, logFile)
	}
	if l.space == nil {
		home := filepath.Join(l.dir, "devsy-home")
		if _, err := os.Stat(home); err != nil {
			_, _, _ = runShell(ctx, l.dir, shQuote(l.req.Devsy)+" provider add docker", []string{"DEVSY_HOME=" + home}, "")
		}
		ws := &devsyWorkspace{
			binary: l.req.Devsy, home: home, dir: l.scratch,
			id: "land-" + short(l.record.Result), log: filepath.Join(l.dir, "logs", "workspace.log"),
		}
		ws.remove()
		if err := ws.up(ctx); err != nil {
			return err.Error(), -1, err
		}
		l.space = ws
	}
	return l.space.run(ctx, command, nil, logFile)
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

func (l *lander) failed(ctx context.Context, tip string, failed Check, out string) LandRecord {
	l.record.Check = failed.Name
	l.record.Output = tail(out, 20)
	if l.log.Verified != tip || time.Since(l.log.VerifiedAt) > recheckValid {
		if err := l.reset(tip); err == nil {
			if _, _, ok := l.runChecks(ctx, []Check{failed}, "recheck-"+short(tip)); !ok {
				return l.answer(landUnstable,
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
	return l.answer(landFailsCombined,
		fmt.Sprintf("%s passes on %s alone and fails with your result added; it meets %s there", failed.Name, l.req.Onto, on),
		fmt.Sprintf("Merge %s into your work, change it so that %s passes together with what was added since your base, and hand the result in again.", l.req.Onto, failed.Name))
}

func (l *lander) publish(tip, result string, files []string) (LandRecord, error) {
	candidate, err := git(l.scratch, "rev-parse", "HEAD")
	if err != nil {
		return LandRecord{}, err
	}
	if _, err := git(l.scratch, "push", "-q", "-f", "origin", candidate+":refs/devsy/land/candidate"); err != nil {
		return LandRecord{}, err
	}
	if _, err := git(l.req.Repo, "update-ref", "refs/heads/"+l.req.Onto, candidate, tip); err != nil {
		return l.answer(landRefused, l.req.Onto+" moved while the checks ran", "Hand the result in again."), nil
	}
	l.log.Landings = append(l.log.Landings, Landing{
		Task: l.req.Task, Goal: l.req.Goal, Result: result, Tip: candidate, Files: files, At: time.Now().UTC(),
	})
	if err := l.saveLog(); err != nil {
		return LandRecord{}, err
	}
	l.record.Previous = tip
	l.record.Tip = candidate
	return l.answer(landAdded, "", "Start further work from "+l.req.Onto+"."), nil
}

func landExit(outcome string) int {
	switch outcome {
	case landAdded, landAlreadyAdded:
		return 0
	case landConflict, landFailsCombined:
		return 2
	}
	return 3
}

func parseChecks(values []string) ([]Check, error) {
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
