package land

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

type answered struct{ record Record }

func (answered) Error() string { return "answered" }

func (l *lander) stop(outcome, reason, advice string) error {
	return answered{record: l.answer(outcome, reason, advice)}
}

func settle(err error) (Record, error) {
	if done, ok := errors.AsType[answered](err); ok {
		return done.record, nil
	}
	return Record{}, err
}

type entry struct {
	tip    string
	result string
	checks []Check
}

func (l *lander) sharedTip() (string, error) {
	ref := "refs/heads/" + l.req.Onto
	tip, err := git(l.req.Repo, "rev-parse", "--verify", "-q", ref)
	if err != nil {
		if tip, err = l.startBranch(ref); err != nil {
			return "", err
		}
	}
	l.record.Tip = tip
	if l.checkedOut(ref) {
		return "", l.stop(
			Refused,
			"branch "+l.req.Onto+" is checked out in a working folder, and moving it would make that folder look changed",
			"Use a shared branch that nobody has checked out.",
		)
	}
	return tip, nil
}

func (l *lander) startBranch(ref string) (string, error) {
	if l.req.From == "" {
		return "", l.stop(Refused, "branch "+l.req.Onto+" does not exist",
			"Name an existing branch, or pass the commit to start it from.")
	}
	tip, err := git(l.req.Repo, "rev-parse", "--verify", l.req.From+"^{commit}")
	if err != nil {
		return "", err
	}
	if _, err := git(l.req.Repo, "update-ref", ref, tip, ""); err != nil {
		return "", err
	}
	return tip, nil
}

func (l *lander) admit(tip string) (string, error) {
	result, err := git(l.req.Repo, "rev-parse", "--verify", l.req.Result+"^{commit}")
	if err != nil {
		return "", l.stop(
			Refused,
			"cannot find the result "+l.req.Result,
			"Pass a branch or commit of this repository.",
		)
	}
	l.record.Result = result
	base, err := git(l.req.Repo, "merge-base", tip, result)
	if err != nil {
		return "", l.stop(
			Refused,
			"the result shares no history with "+l.req.Onto,
			"Start the work from "+l.req.Onto+".",
		)
	}
	l.record.Base = base
	if base == result {
		return "", l.stop(AlreadyAdded, "", "")
	}
	l.record.Since = l.since(base, tip)
	if !l.req.AllowContract && l.touchesChecks(base, result) {
		return "", l.stop(Refused, "the result changes the project's own checks in .devsy/",
			"Leave .devsy/ as it is; a person changes the checks.")
	}
	return result, nil
}

func (l *lander) enter() (entry, error) {
	tip, err := l.sharedTip()
	if err != nil {
		return entry{}, err
	}
	result, err := l.admit(tip)
	if err != nil {
		return entry{}, err
	}
	checks, err := l.checks(tip)
	if err != nil || len(checks) == 0 {
		return entry{}, l.stop(Refused, "the project names no checks",
			"Pass checks, or add .devsy/delivery.json with a test command to "+l.req.Onto+".")
	}
	return entry{tip: tip, result: result, checks: checks}, nil
}

func (l *lander) land(ctx context.Context) (Record, error) {
	in, err := l.enter()
	if err != nil {
		return settle(err)
	}
	if err := l.prepare(in.tip, in.result); err != nil {
		return Record{}, err
	}
	if conflicted := l.merge(in.result); len(conflicted) > 0 {
		l.record.Files = conflicted
		return l.answer(
			Conflict,
			fmt.Sprintf("%s changed on %s since your base%s",
				strings.Join(conflicted, ", "), l.req.Onto, l.whoTouched(conflicted)),
			fmt.Sprintf(
				"Merge %s into your work, keep what was added there, run your checks and hand the result in again.",
				l.req.Onto,
			),
		), nil
	}
	if err := l.export("HEAD"); err != nil {
		return Record{}, err
	}
	failed, out, ok := l.runChecks(ctx, in.checks, short(in.result))
	if err := errors.Join(ctx.Err(), l.broken); err != nil {
		return Record{}, err
	}
	if !ok {
		record := l.failed(ctx, in.tip, failure{check: failed, out: out})
		return record, l.broken
	}
	return l.publish(in.tip)
}

type failure struct {
	check Check
	out   string
}

func (l *lander) failed(ctx context.Context, tip string, f failure) Record {
	name := f.check.Name
	l.record.Check = name
	l.record.Output = tail(f.out, 20)
	if _, _, ok := l.runChecks(ctx, []Check{f.check}, "again-"+short(l.record.Result)); ok {
		return l.answer(
			Unstable,
			name+" failed once and passed when run again on the same code, so it does not give the same answer every time",
			"Hand the result in again. If your result made the check unreliable, fix that first; "+
				"otherwise a person should look at the check.",
		)
	}
	if ctx.Err() != nil {
		return l.answer(Refused, "stopped while checking", handInAgain)
	}
	if l.branchFails(ctx, tip, f.check) {
		return l.answer(
			Unstable,
			fmt.Sprintf("%s fails on %s itself, without your result", name, l.req.Onto),
			"Nothing is wrong with this result as far as Devsy can tell. A person should look at the branch "+
				"or the environment; hand the result in again afterwards.",
		)
	}
	return l.answer(
		FailsCombined,
		fmt.Sprintf("%s passes on %s alone and fails with your result added; it meets %s there",
			name, l.req.Onto, l.met()),
		fmt.Sprintf(
			"Merge %s into your work, change it so that %s passes together with what was added "+
				"since your base, and hand the result in again.",
			l.req.Onto,
			name,
		),
	)
}

func (l *lander) branchFails(ctx context.Context, tip string, check Check) bool {
	verified := fmt.Sprintf("%s %q %q", tip, check.Name, check.Run)
	if l.log.Verified == verified && time.Since(l.log.VerifiedAt) <= recheckValid {
		return false
	}
	if err := l.export(tip); err != nil {
		return false
	}
	if _, _, ok := l.runChecks(ctx, []Check{check}, "recheck-"+short(tip)); !ok {
		return true
	}
	l.log.Verified, l.log.VerifiedAt = verified, time.Now()
	_ = l.saveLog()
	return false
}

func (l *lander) met() string {
	if len(l.record.Since) == 0 {
		return "what is on " + l.req.Onto
	}
	names := make([]string, 0, len(l.record.Since))
	for _, landing := range l.record.Since {
		names = append(names, landing.Task)
	}
	return strings.Join(names, ", ")
}

func (l *lander) publish(tip string) (Record, error) {
	if l.checkedOut("refs/heads/" + l.req.Onto) {
		return l.answer(
			Refused,
			"branch "+l.req.Onto+" was checked out in a working folder while the checks ran",
			"Use a shared branch that nobody has checked out.",
		), nil
	}
	candidate, moved, err := l.advance(tip)
	if err != nil {
		return Record{}, err
	}
	if !moved {
		l.moved = true
		return l.answer(
			Refused,
			l.req.Onto+" was moved by someone else while the checks ran, twice",
			handInAgain,
		), nil
	}
	l.record.Previous = tip
	l.record.Tip = candidate
	return l.answer(Added, "", "Start further work from "+l.req.Onto+"."), nil
}
