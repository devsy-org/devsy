package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

const maxUnstable = 3

var errCrash = errors.New("stopped by the crash hook")

type result struct {
	task   string
	token  int
	record Record
}

type activeRun struct {
	cancel context.CancelFunc
	token  int
}

type Engine struct {
	Dir            string
	PlanFile       string
	Runner         Runner
	Out            io.Writer
	Devsy          string
	CrashAfter     func(*State) bool
	CrashAfterPush func(*State) bool
	OnLoop         func(*State)

	plan        *Plan
	state       *State
	store       string
	integ       string
	integSpace  *devsyWorkspace
	results     chan result
	running     map[string]*activeRun
	wg          sync.WaitGroup
	tokens      int
	crashed     bool
	lastPlanErr string
}

func (e *Engine) Run(ctx context.Context) (*State, error) {
	if err := e.open(); err != nil {
		return nil, err
	}
	for {
		if e.crashed {
			e.stopAll()
			return e.state, errCrash
		}
		if ctx.Err() != nil {
			e.stopAll()
			e.requeueRunning("interrupted")
			e.save()
			return e.state, ctx.Err()
		}
		if e.OnLoop != nil {
			e.OnLoop(e.state)
		}
		e.reloadPlan()
		for !e.crashed && ctx.Err() == nil && e.state.Unstable < maxUnstable {
			next := e.nextToAdd()
			if next == "" {
				break
			}
			e.integrate(ctx, next)
		}
		if e.crashed {
			continue
		}
		if e.state.Unstable >= maxUnstable {
			e.stopAll()
			e.requeueRunning("stopped")
			break
		}
		e.startRunnable(ctx)
		if len(e.running) == 0 && e.nextToAdd() == "" {
			break
		}
		select {
		case r := <-e.results:
			e.handle(r)
		case <-time.After(200 * time.Millisecond):
		case <-ctx.Done():
		}
	}
	e.finish(ctx)
	e.closeWorkspace()
	if e.crashed {
		return e.state, errCrash
	}
	return e.state, nil
}

func (e *Engine) open() error {
	plan, hash, err := LoadPlan(e.PlanFile)
	if err != nil {
		return err
	}
	if !filepath.IsAbs(plan.Source) {
		plan.Source = filepath.Join(filepath.Dir(e.PlanFile), plan.Source)
	}
	if err := os.MkdirAll(filepath.Join(e.Dir, "integration"), 0o755); err != nil {
		return err
	}
	e.store = filepath.Join(e.Dir, "team.git")
	e.integ = filepath.Join(e.Dir, "integrate")
	e.results = make(chan result, 64)
	e.running = map[string]*activeRun{}
	if e.Out == nil {
		e.Out = io.Discard
	}
	if e.Runner == nil {
		e.Runner = &standinRunner{dir: e.Dir, devsy: e.Devsy, name: plan.Name}
	}
	if e.Devsy != "" {
		home := filepath.Join(e.Dir, "devsy-home")
		if _, statErr := os.Stat(home); statErr != nil {
			command := shQuote(e.Devsy) + " provider add docker"
			if out, code, runErr := runShell(context.Background(), e.Dir, command, []string{"DEVSY_HOME=" + home}, ""); runErr != nil || code != 0 {
				return fmt.Errorf("cannot prepare devsy: %s", tail(out, 5))
			}
		}
	}
	state, err := loadState(e.Dir)
	if err != nil {
		return err
	}
	if state == nil {
		state, err = e.create(plan)
		if err != nil {
			return err
		}
	} else if state.Name != plan.Name {
		return fmt.Errorf("%s holds plan %s, not %s", e.Dir, state.Name, plan.Name)
	}
	e.state = state
	e.plan = plan
	if err := e.recover(); err != nil {
		return err
	}
	e.reconcile(plan, hash, len(state.Order) == 0)
	e.save()
	return nil
}

func (e *Engine) create(plan *Plan) (*State, error) {
	base, err := git(plan.Source, "rev-parse", plan.Base+"^{commit}")
	if err != nil {
		return nil, err
	}
	_ = os.RemoveAll(e.store)
	if _, err := git(e.Dir, "clone", "-q", "--bare", plan.Source, e.store); err != nil {
		return nil, err
	}
	if _, err := git(e.store, "update-ref", e.teamRef(plan.Name), base); err != nil {
		return nil, err
	}
	return &State{Name: plan.Name, Source: plan.Source, BaseCommit: base, Head: base, Tasks: map[string]*TaskState{}}, nil
}

func (e *Engine) teamRef(name string) string { return "refs/heads/team/" + name }

func (e *Engine) recover() error {
	_ = os.RemoveAll(e.integ)
	if _, err := git(e.Dir, "clone", "-q", e.store, e.integ); err != nil {
		return err
	}
	e.state.Outcome = ""
	e.state.Unstable = 0
	if p := e.state.Integrating; p != nil {
		head, err := git(e.store, "rev-parse", e.teamRef(e.state.Name))
		if err != nil {
			return err
		}
		if head == p.Candidate {
			e.landed(p.Task, p.Candidate)
			e.note(p.Task, "restart", "its result had reached the team branch before the stop, so it counts as added")
		}
		e.state.Integrating = nil
	}
	if killed := killLeftovers(filepath.Join(e.Dir, "pids")); killed > 0 {
		e.note("", "restart", fmt.Sprintf("stopped %d agents that an earlier run left behind", killed))
	}
	e.requeueRunning("restart")
	return nil
}

func (e *Engine) requeueRunning(kind string) {
	for _, id := range e.state.Order {
		t := e.state.Tasks[id]
		if t.Status == statusRunning {
			t.Status = statusPending
			e.note(id, kind, "was running when the plan stopped and starts again")
		}
	}
}

func (e *Engine) reloadPlan() {
	plan, hash, err := LoadPlan(e.PlanFile)
	if err != nil {
		if err.Error() != e.lastPlanErr {
			e.lastPlanErr = err.Error()
			e.note("", "plan_refused", "the edited plan is not used: "+err.Error())
			e.save()
		}
		return
	}
	e.lastPlanErr = ""
	if hash == e.state.PlanHash {
		return
	}
	if !filepath.IsAbs(plan.Source) {
		plan.Source = filepath.Join(filepath.Dir(e.PlanFile), plan.Source)
	}
	if plan.Name != e.state.Name || plan.Source != e.state.Source {
		e.note("", "plan_refused", "the name and source cannot change while a plan runs")
		e.state.PlanHash = hash
		e.save()
		return
	}
	e.reconcile(plan, hash, false)
	e.save()
}

func (e *Engine) reconcile(plan *Plan, hash string, first bool) {
	if !first && e.state.PlanHash != hash {
		e.note("", "replan", "the plan file changed")
	}
	for i := range plan.Tasks {
		spec := &plan.Tasks[i]
		t := e.state.Tasks[spec.ID]
		switch {
		case t == nil:
			e.state.Tasks[spec.ID] = &TaskState{ID: spec.ID, Status: statusPending, SpecHash: spec.Hash()}
			e.state.Order = append(e.state.Order, spec.ID)
			if !first {
				e.note(spec.ID, "added", "new task in the plan")
			}
		case t.Status == statusDropped:
			e.reset(t, spec)
			e.note(spec.ID, "added", "task is back in the plan")
		case t.SpecHash != spec.Hash() && t.Status == statusIntegrated:
			t.SpecHash = spec.Hash()
			e.note(spec.ID, "change_ignored", "already part of the result; add a new task to change it")
		case t.SpecHash != spec.Hash():
			e.cancel(spec.ID)
			e.reset(t, spec)
			e.note(spec.ID, "changed", "task was edited and starts over")
		}
	}
	for _, id := range e.state.Order {
		t := e.state.Tasks[id]
		if plan.Task(id) != nil || t.Status == statusDropped || t.Status == statusIntegrated {
			continue
		}
		e.cancel(id)
		t.Status = statusDropped
		e.note(id, "dropped", "no longer in the plan")
	}
	for i := range plan.Tasks {
		e.state.Tasks[plan.Tasks[i].ID].Needs = plan.Tasks[i].Needs
	}
	e.plan = plan
	e.state.PlanHash = hash
}

func (e *Engine) reset(t *TaskState, spec *TaskSpec) {
	*t = TaskState{ID: t.ID, Status: statusPending, SpecHash: spec.Hash(), Runs: t.Runs}
}

func (e *Engine) cancel(id string) {
	if run, ok := e.running[id]; ok {
		run.cancel()
		delete(e.running, id)
	}
	e.state.Queue = slices.DeleteFunc(e.state.Queue, func(q string) bool { return q == id })
	e.state.Redo = slices.DeleteFunc(e.state.Redo, func(q string) bool { return q == id })
}

func (e *Engine) stopAll() {
	for id, run := range e.running {
		run.cancel()
		delete(e.running, id)
	}
	e.wg.Wait()
}

func (e *Engine) nextToAdd() string {
	e.state.Redo = slices.DeleteFunc(e.state.Redo, func(id string) bool {
		t := e.state.Tasks[id]
		return t == nil || (t.Status != statusPending && t.Status != statusRunning && t.Status != statusReady)
	})
	if len(e.state.Redo) > 0 {
		if slices.Contains(e.state.Queue, e.state.Redo[0]) {
			return e.state.Redo[0]
		}
		return ""
	}
	if len(e.state.Queue) > 0 {
		return e.state.Queue[0]
	}
	return ""
}

func (e *Engine) redoTurn(id string) (waits, first bool) {
	index := slices.Index(e.state.Redo, id)
	return index > 0, index == 0
}

func (e *Engine) startRunnable(ctx context.Context) {
	for _, id := range e.state.Order {
		if len(e.running) >= e.plan.Parallel {
			return
		}
		t := e.state.Tasks[id]
		spec := e.plan.Task(id)
		if t.Status != statusPending || spec == nil || !e.needsMet(spec) {
			continue
		}
		waits, first := e.redoTurn(id)
		if waits || e.collides(spec, !first) {
			continue
		}
		e.start(ctx, t, spec)
	}
}

func (e *Engine) needsMet(spec *TaskSpec) bool {
	for _, n := range spec.Needs {
		if e.state.Tasks[n].Status != statusIntegrated {
			return false
		}
	}
	return true
}

func (e *Engine) collides(spec *TaskSpec, withWaiting bool) bool {
	for id := range e.running {
		other := e.plan.Task(id)
		if other != nil && scopesOverlap(spec.Paths, other.Paths) {
			return true
		}
	}
	if !withWaiting {
		return false
	}
	for _, id := range e.state.Queue {
		other := e.plan.Task(id)
		if other != nil && scopesOverlap(spec.Paths, other.Paths) {
			return true
		}
	}
	return false
}

func (e *Engine) start(ctx context.Context, t *TaskState, spec *TaskSpec) {
	if t.Attempt == 0 {
		t.Attempt = 1
	}
	agents := e.plan.agentsFor(spec)
	t.Agent = agents[t.AgentIndex%len(agents)]
	t.Base = e.state.Head
	t.Status = statusRunning
	t.Commit = ""
	t.Runs++
	runID := spec.ID
	if t.Attempt > 1 {
		runID = fmt.Sprintf("%s-a%d", spec.ID, t.Attempt)
	}
	file := TaskFile{
		ID: runID, Goal: spec.Goal, Source: e.store, Base: t.Base, Checks: spec.Checks, Paths: spec.Paths, Pages: spec.Pages,
		Feedback: t.Feedback, Answer: t.Answer, Deliver: "branch", MaxAttempts: 1, Agent: e.plan.Agents[t.Agent],
	}
	e.tokens++
	token := e.tokens
	taskCtx, cancel := context.WithTimeout(ctx, e.plan.TaskTimeout())
	e.running[spec.ID] = &activeRun{cancel: cancel, token: token}
	e.note(spec.ID, "started", fmt.Sprintf("attempt %d with %s on %s", t.Attempt, t.Agent, short(t.Base)))
	e.save()
	agent := t.Agent
	id := spec.ID
	e.wg.Add(1)
	go func() {
		defer e.wg.Done()
		record := e.Runner.Run(taskCtx, file, agent)
		cancel()
		e.results <- result{task: id, token: token, record: record}
	}()
}

func (e *Engine) handle(r result) {
	run, ok := e.running[r.task]
	if !ok || run.token != r.token {
		return
	}
	delete(e.running, r.task)
	t := e.state.Tasks[r.task]
	t.Evidence = r.record.EvidenceDir
	switch r.record.Outcome {
	case outcomeDelivered:
		t.Status = statusReady
		t.Commit = r.record.Commit
		t.Reason = ""
		e.state.Queue = append(e.state.Queue, r.task)
		e.note(r.task, "delivered", "passed its own checks as "+short(t.Commit))
	case outcomeNeedsPerson:
		t.Status = statusBlocked
		t.Question = r.record.Question
		t.Reason = "waiting for an answer"
		e.note(r.task, "question", r.record.Question)
	default:
		e.note(r.task, "rejected", oneLine(r.record.Reason))
		e.retry(t, r.record.Reason, true)
	}
	e.save()
}

func (e *Engine) retry(t *TaskState, feedback string, reassign bool) {
	t.Commit = ""
	t.Reason = oneLine(feedback)
	if t.Attempt >= e.plan.MaxAttempts {
		t.Status = statusBlocked
		e.note(t.ID, "blocked", fmt.Sprintf("gave up after %d attempts: %s", t.Attempt, t.Reason))
		return
	}
	t.Attempt++
	t.Status = statusPending
	t.Feedback = feedback
	inRedo := slices.Contains(e.state.Redo, t.ID)
	switch {
	case reassign && inRedo:
		e.state.Redo = slices.DeleteFunc(e.state.Redo, func(id string) bool { return id == t.ID })
	case !reassign && !inRedo:
		e.state.Redo = append(e.state.Redo, t.ID)
	}
	if spec := e.plan.Task(t.ID); reassign && spec != nil && len(e.plan.agentsFor(spec)) > 1 {
		agents := e.plan.agentsFor(spec)
		t.AgentIndex++
		e.note(t.ID, "reassigned", "next attempt goes to "+agents[t.AgentIndex%len(agents)])
	}
}

func (e *Engine) landedSince(base string) []string {
	start := 0
	for i, step := range e.state.Sequence {
		if step.Head == base {
			start = i + 1
		}
	}
	var ids []string
	for _, step := range e.state.Sequence[start:] {
		ids = append(ids, step.Task)
	}
	return ids
}

func (e *Engine) describeLanded(tasks []string) string {
	var b strings.Builder
	for _, step := range e.state.Sequence {
		if !slices.Contains(tasks, step.Task) {
			continue
		}
		goal := ""
		if spec := e.plan.Task(step.Task); spec != nil {
			goal = firstLine(spec.Goal)
		}
		files, _ := git(e.integ, "diff", "--name-only", step.Head+"^", step.Head)
		fmt.Fprintf(&b, "Added since you started: %s (%s) changed %s\n", step.Task, goal, strings.ReplaceAll(files, "\n", ", "))
	}
	return b.String()
}

func (e *Engine) whoChanged(tasks, files []string) []string {
	var touching []string
	for _, step := range e.state.Sequence {
		if !slices.Contains(tasks, step.Task) {
			continue
		}
		changed, err := git(e.integ, "diff", "--name-only", step.Head+"^", step.Head)
		if err != nil {
			continue
		}
		for _, file := range strings.Split(changed, "\n") {
			if slices.Contains(files, file) {
				touching = append(touching, step.Task)
				break
			}
		}
	}
	return touching
}

func (e *Engine) integrate(ctx context.Context, id string) {
	t := e.state.Tasks[id]
	pop := func() {
		e.state.Queue = slices.DeleteFunc(e.state.Queue, func(q string) bool { return q == id })
	}
	fail := func(err error) {
		pop()
		t.Status = statusBlocked
		t.Reason = err.Error()
		e.note(id, "blocked", "could not be added: "+firstLine(err.Error()))
		e.save()
	}
	head := e.state.Head
	if _, err := git(e.integ, "fetch", "-q", "origin", "+refs/heads/*:refs/remotes/origin/*"); err != nil {
		fail(err)
		return
	}
	if _, err := git(e.integ, "checkout", "-q", "-f", "--detach", head); err != nil {
		fail(err)
		return
	}
	_, _ = git(e.integ, "clean", "-qfdx")
	landed := e.landedSince(t.Base)
	others := strings.Join(landed, ", ")
	if _, err := git(e.integ, "cherry-pick", "--keep-redundant-commits", t.Commit); err != nil {
		files, _ := git(e.integ, "diff", "--name-only", "--diff-filter=U")
		_, _ = git(e.integ, "cherry-pick", "--abort")
		if touching := e.whoChanged(landed, strings.Split(files, "\n")); len(touching) > 0 {
			others = strings.Join(touching, ", ")
		}
		files = strings.ReplaceAll(files, "\n", ", ")
		pop()
		e.note(id, "conflict", fmt.Sprintf("edits %s, which %s changed first", files, others))
		e.retry(t, fmt.Sprintf("Your change no longer applies: %s also changed in tasks that finished first (%s). "+
			"Make the change again on the new base and keep what they added.\n%s", files, others, e.describeLanded(landed)), false)
		e.save()
		return
	}
	for _, check := range e.plan.Checks {
		logFile := filepath.Join(e.Dir, "integration", fmt.Sprintf("%02d-%s-%s.log", len(e.state.Sequence)+1, id, check.Name))
		out, code, err := e.check(ctx, check.Run, logFile)
		if ctx.Err() != nil {
			return
		}
		if err != nil || code != 0 {
			if e.baseUnstable(ctx, head, check) {
				return
			}
			pop()
			on := others
			if on == "" {
				on = "the base"
			}
			e.note(id, "combined_failed", fmt.Sprintf("passes alone, but %s fails once it joins %s", check.Name, on))
			e.retry(t, fmt.Sprintf("Your change passed its own checks, but the whole project's check %q fails when it is combined with %s:\n%s\n"+
				"Make the change again on the new base so that both work together.\n%s", check.Name, on, tail(out, 15), e.describeLanded(landed)), false)
			e.save()
			return
		}
	}
	candidate, err := git(e.integ, "rev-parse", "HEAD")
	if err != nil {
		fail(err)
		return
	}
	e.state.Integrating = &Pending{Task: id, Candidate: candidate}
	e.save()
	if e.crashed {
		return
	}
	if _, err := git(e.integ, "push", "-q", "origin", candidate+":"+e.teamRef(e.state.Name)); err != nil {
		e.state.Integrating = nil
		fail(err)
		return
	}
	if e.CrashAfterPush != nil && e.CrashAfterPush(e.state) {
		e.crashed = true
		return
	}
	e.landed(id, candidate)
	e.state.Integrating = nil
	e.state.Unstable = 0
	e.note(id, "integrated", "whole-project checks pass with it; team branch is now "+short(candidate))
	e.save()
}

func (e *Engine) baseUnstable(ctx context.Context, head string, check Check) bool {
	if _, err := git(e.integ, "checkout", "-q", "-f", "--detach", head); err != nil {
		return false
	}
	_, _ = git(e.integ, "clean", "-qfdx")
	logFile := filepath.Join(e.Dir, "integration", "recheck-"+check.Name+".log")
	_, code, err := e.check(ctx, check.Run, logFile)
	if ctx.Err() != nil {
		return true
	}
	if err == nil && code == 0 {
		return false
	}
	e.state.Unstable++
	e.note("", "checks_unstable", fmt.Sprintf("%s fails on the team branch itself, which passed before, so no task is blamed (time %d)", check.Name, e.state.Unstable))
	e.save()
	return true
}

func (e *Engine) landed(id, candidate string) {
	t := e.state.Tasks[id]
	t.Status = statusIntegrated
	t.Reason = ""
	t.Feedback = ""
	e.state.Head = candidate
	e.state.Sequence = append(e.state.Sequence, Step{Task: id, Head: candidate})
	e.state.Queue = slices.DeleteFunc(e.state.Queue, func(q string) bool { return q == id })
}

func (e *Engine) finish(ctx context.Context) {
	e.state.FinalChecks = nil
	passed := true
	_, _ = git(e.integ, "checkout", "-q", "-f", "--detach", e.state.Head)
	_, _ = git(e.integ, "clean", "-qfdx")
	for _, check := range e.plan.Checks {
		logFile := filepath.Join(e.Dir, "integration", "final-"+check.Name+".log")
		out, code, err := e.check(ctx, check.Run, logFile)
		gate := Gate{Name: check.Name, Checker: "host", Passed: err == nil && code == 0, Evidence: []Evidence{{Path: logFile}}}
		if !gate.Passed {
			gate.Detail = tail(out, 15)
			passed = false
		}
		e.state.FinalChecks = append(e.state.FinalChecks, gate)
	}
	open := 0
	for _, id := range e.state.Order {
		if s := e.state.Tasks[id].Status; s != statusIntegrated && s != statusDropped {
			open++
		}
	}
	switch {
	case e.state.Unstable >= maxUnstable:
		e.state.Outcome = "checks_unstable"
	case !passed:
		e.state.Outcome = "checks_failed"
	case open > 0:
		e.state.Outcome = "partial"
	default:
		e.state.Outcome = "complete"
	}
	e.note("", "finished", fmt.Sprintf("%s: %d of %d tasks in the result, team branch at %s",
		e.state.Outcome, len(e.state.Sequence), len(e.state.Sequence)+open, short(e.state.Head)))
	e.save()
}

func (e *Engine) check(ctx context.Context, command, logFile string) (string, int, error) {
	if e.Devsy == "" {
		return runShell(ctx, e.integ, command, nil, logFile)
	}
	if e.integSpace == nil {
		ws := &devsyWorkspace{
			binary: e.Devsy, home: filepath.Join(e.Dir, "devsy-home"), dir: e.integ,
			id: strings.ToLower("team-" + e.state.Name + "-whole"), log: filepath.Join(e.Dir, "integration", "workspace.log"),
		}
		ws.remove()
		if err := ws.up(ctx); err != nil {
			return err.Error(), -1, err
		}
		e.integSpace = ws
	}
	return e.integSpace.run(ctx, command, nil, logFile)
}

func (e *Engine) closeWorkspace() {
	if e.integSpace != nil {
		e.integSpace.remove()
		e.integSpace = nil
	}
}

func (e *Engine) note(task, kind, detail string) {
	e.state.event(task, kind, detail)
	label := task
	if label == "" {
		label = "plan"
	}
	fmt.Fprintf(e.Out, "%s  %-10s %-16s %s\n", time.Now().UTC().Format("15:04:05"), label, kind, detail)
}

func (e *Engine) save() {
	if e.crashed {
		return
	}
	if err := e.state.save(e.Dir); err != nil {
		fmt.Fprintln(e.Out, "cannot save state:", err)
	}
	if e.CrashAfter != nil && e.CrashAfter(e.state) {
		e.crashed = true
	}
}
