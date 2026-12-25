package main

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
)

func (e *Engine) sequence() []Step {
	return append(slices.Clone(e.state.Sequence), e.stack...)
}

func (e *Engine) dequeue(id string) {
	e.state.Queue = slices.DeleteFunc(e.state.Queue, func(q string) bool { return q == id })
}

func (e *Engine) cannotAdd(ids []string, err error) {
	for _, id := range ids {
		t := e.state.Tasks[id]
		e.dequeue(id)
		t.Status = statusBlocked
		t.Reason = err.Error()
		e.note(id, "blocked", "could not be added: "+firstLine(err.Error()))
	}
	e.save()
}

func (e *Engine) checkout(head string) error {
	if _, err := git(e.integ, "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*"); err != nil {
		return err
	}
	if _, err := git(e.integ, "checkout", "-q", "-f", "--detach", head); err != nil {
		return err
	}
	_, _ = git(e.integ, "clean", "-qfdx")
	return nil
}

func (e *Engine) pick(id string) bool {
	t := e.state.Tasks[id]
	landed := e.landedSince(t.Base)
	if _, err := git(e.integ, "cherry-pick", "--keep-redundant-commits", t.Commit); err == nil {
		head, _ := git(e.integ, "rev-parse", "HEAD")
		e.stack = append(e.stack, Step{Task: id, Head: head})
		return true
	}
	files, _ := git(e.integ, "diff", "--name-only", "--diff-filter=U")
	_, _ = git(e.integ, "cherry-pick", "--abort")
	others := strings.Join(landed, ", ")
	if touching := e.whoChanged(landed, strings.Split(files, "\n")); len(touching) > 0 {
		others = strings.Join(touching, ", ")
	}
	files = strings.ReplaceAll(files, "\n", ", ")
	e.dequeue(id)
	e.note(id, "conflict", fmt.Sprintf("edits %s, which %s changed first", files, others))
	e.retry(t, fmt.Sprintf("Your change no longer applies: %s also changed in tasks that finished first (%s). "+
		"Make the change again on the new base and keep what they added.\n%s", files, others, e.describeLanded(landed)), false)
	return false
}

func (e *Engine) runChecks(ctx context.Context, label string) (Check, string, bool) {
	for _, check := range e.plan.Checks {
		logFile := filepath.Join(e.Dir, "integration", fmt.Sprintf("%03d-%s-%s.log", e.state.Saves, label, check.Name))
		out, code, err := e.check(ctx, check.Run, logFile)
		if err != nil || code != 0 {
			return check, out, false
		}
	}
	return Check{}, "", true
}

func (e *Engine) addResults(ctx context.Context, ids []string) {
	if len(e.state.Redo) > 0 && !(len(ids) == 1 && ids[0] == e.state.Redo[0]) {
		return
	}
	head := e.state.Head
	if err := e.checkout(head); err != nil {
		e.cannotAdd(ids, err)
		return
	}
	e.stack = nil
	defer func() { e.stack = nil }()
	sentBack := false
	for _, id := range ids {
		if !e.pick(id) {
			sentBack = true
		}
	}
	if sentBack {
		e.save()
	}
	steps := slices.Clone(e.stack)
	if len(steps) == 0 || e.crashed {
		return
	}
	label := steps[0].Task
	if len(steps) > 1 {
		label = fmt.Sprintf("%s-and-%d-more", label, len(steps)-1)
	}
	failed, out, ok := e.runChecks(ctx, label)
	if ctx.Err() != nil {
		return
	}
	if ok {
		e.publish(steps)
		return
	}
	if e.baseUnstable(ctx, head, failed) {
		return
	}
	if len(steps) == 1 {
		e.failsCombined(steps[0].Task, failed, out)
		return
	}
	names := make([]string, 0, len(steps))
	for _, step := range steps {
		names = append(names, step.Task)
	}
	e.note("", "batch_split", fmt.Sprintf("%s fails with %s added together; testing them in two halves", failed.Name, strings.Join(names, ", ")))
	e.save()
	e.stack = nil
	mid := len(names) / 2
	for _, half := range [][]string{names[:mid], names[mid:]} {
		if e.crashed || ctx.Err() != nil || e.state.Unstable >= maxUnstable {
			return
		}
		e.addResults(ctx, half)
	}
}

func (e *Engine) failsCombined(id string, failed Check, out string) {
	t := e.state.Tasks[id]
	e.stack = nil
	landed := e.landedSince(t.Base)
	on := strings.Join(landed, ", ")
	if on == "" {
		on = "the base"
	}
	e.dequeue(id)
	e.note(id, "combined_failed", fmt.Sprintf("passes alone, but %s fails once it joins %s", failed.Name, on))
	e.retry(t, fmt.Sprintf("Your change passed its own checks, but the whole project's check %q fails when it is combined with %s:\n%s\n"+
		"Make the change again on the new base so that both work together.\n%s", failed.Name, on, tail(out, 15), e.describeLanded(landed)), false)
	e.save()
}

func (e *Engine) publish(steps []Step) {
	candidate := steps[len(steps)-1].Head
	ids := make([]string, 0, len(steps))
	for _, step := range steps {
		ids = append(ids, step.Task)
	}
	e.stack = nil
	e.state.Integrating = &Pending{Candidate: candidate, Batch: steps}
	e.save()
	if e.crashed {
		return
	}
	if _, err := git(e.integ, "push", "-q", "origin", candidate+":"+e.teamRef(e.state.Name)); err != nil {
		e.state.Integrating = nil
		e.cannotAdd(ids, err)
		return
	}
	if e.CrashAfterPush != nil && e.CrashAfterPush(e.state) {
		e.crashed = true
		return
	}
	together := ""
	if len(steps) > 1 {
		together = fmt.Sprintf(" (tested together with %d others)", len(steps)-1)
	}
	for _, step := range steps {
		e.landed(step.Task, step.Head)
		e.note(step.Task, "integrated", "whole-project checks pass with it"+together+"; team branch is now "+short(step.Head))
	}
	e.state.Integrating = nil
	e.state.Unstable = 0
	e.save()
}
