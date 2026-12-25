package workspacemove

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

var ErrCrash = errors.New("simulated crash")

const (
	stepPreflight  = "preflight"
	stepStopSource = "stop-source"
	stepPrepare    = "prepare-target"

	undoTimeout    = 5 * time.Minute
	defaultHealthy = 90 * time.Second
)

type Hooks struct {
	BeforeStep func(name string) error
	AfterStep  func(name string) error
	CutStream  func(name string) int64
}

type Engine struct {
	Journal        *Journal
	Hooks          Hooks
	Logf           func(format string, args ...any)
	VerifyCommands map[string]string
	HealthTimeout  time.Duration
	Relocation     Relocation
}

type Relocation interface {
	Prepare(ctx context.Context, journal *Journal) error
	Remove(ctx context.Context, journal *Journal) error
}

var errNoRelocation = errors.New("this move rewrites files on the target, which needs devsy")

type stepFunc func(ctx context.Context, step *Step) error

type namedStep struct {
	name string
	run  stepFunc
}

func (e *Engine) Run(ctx context.Context) error {
	j := e.Journal
	if err := os.MkdirAll(filepath.Dir(j.path), 0o700); err != nil {
		return err
	}
	if err := e.runnable(); err != nil {
		return err
	}
	unlock, err := j.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := e.begin(ctx); err != nil {
		return err
	}
	if err := e.runSteps(ctx); err != nil {
		return err
	}
	j.State = StateMoved
	j.LastError = ""
	return j.Save()
}

func (e *Engine) runnable() error {
	j := e.Journal
	if j.State != StatePlanned && j.State != StateInProgress {
		return fmt.Errorf("move %s is %s and cannot be run", j.ID, j.State)
	}
	if j.Relocate && e.Relocation == nil {
		return errNoRelocation
	}
	return nil
}

func (e *Engine) runSteps(ctx context.Context) error {
	j := e.Journal
	for _, s := range e.steps() {
		step := j.step(s.name)
		if step.Done {
			e.logf("skip %s (already done)", s.name)
			continue
		}
		if err := e.runStep(ctx, s, step); err != nil {
			return e.fail(ctx, s.name, err)
		}
	}
	return nil
}

func (e *Engine) begin(ctx context.Context) error {
	j := e.Journal
	if j.StartedAt.IsZero() {
		j.StartedAt = time.Now().UTC()
	}
	j.State = StateInProgress
	if err := j.Save(); err != nil {
		return err
	}
	for _, host := range []Host{j.Source, j.Target} {
		if err := e.removeHelpers(ctx, host); err != nil {
			return fmt.Errorf("clear leftovers of an earlier attempt: %w", err)
		}
	}
	return nil
}

func (e *Engine) logf(format string, args ...any) {
	if e.Logf != nil {
		e.Logf(format, args...)
	}
}

func (e *Engine) healthTimeout() time.Duration {
	if e.HealthTimeout == 0 {
		return defaultHealthy
	}
	return e.HealthTimeout
}

func (e *Engine) steps() []namedStep {
	steps := []namedStep{
		{stepPreflight, e.preflight},
		{stepStopSource, e.stopSource},
	}
	steps = append(steps, e.copySteps()...)
	if e.Journal.Relocate {
		steps = append(steps, namedStep{stepPrepare, e.prepareTarget})
	}
	steps = append(steps,
		namedStep{"create-networks", e.createNetworks},
		namedStep{"create-containers", e.createContainers},
	)
	steps = append(steps, e.layerSteps()...)
	return append(steps,
		namedStep{"start-target", e.startTarget},
		namedStep{"check-target", e.checkTarget},
	)
}

func (e *Engine) prepareTarget(ctx context.Context, _ *Step) error {
	return e.Relocation.Prepare(ctx, e.Journal)
}

func (e *Engine) copySteps() []namedStep {
	j := e.Journal
	var steps []namedStep
	if !j.KeepImages {
		for i := range j.Containers {
			c := &j.Containers[i]
			steps = append(
				steps,
				namedStep{"commit:" + c.Name, func(ctx context.Context, step *Step) error {
					return e.commit(ctx, c, step)
				}},
			)
		}
	}
	steps = append(steps, namedStep{"copy-images", e.copyImages})
	for _, v := range j.Volumes {
		steps = append(
			steps,
			namedStep{"copy-volume:" + v.Name, func(ctx context.Context, step *Step) error {
				return e.copyVolume(ctx, v, step)
			}},
		)
	}
	for _, b := range j.Binds {
		steps = append(steps, e.bindSteps(b)...)
	}
	return steps
}

func (e *Engine) bindSteps(b BindPlan) []namedStep {
	var steps []namedStep
	if e.Journal.SetAside {
		steps = append(
			steps,
			namedStep{stepSetAside + b.Target, func(ctx context.Context, step *Step) error {
				return e.setAside(ctx, b, step)
			}},
		)
	}
	return append(
		steps,
		namedStep{stepCopyBind + b.Source, func(ctx context.Context, step *Step) error {
			return e.copyBind(ctx, b, step)
		}},
	)
}

func (e *Engine) layerSteps() []namedStep {
	var steps []namedStep
	if !e.Journal.KeepImages {
		return steps
	}
	for _, c := range e.Journal.Containers {
		steps = append(
			steps,
			namedStep{"copy-layer:" + c.Name, func(ctx context.Context, step *Step) error {
				return e.copyLayer(ctx, c, step)
			}},
		)
	}
	return steps
}

func (e *Engine) runStep(ctx context.Context, s namedStep, step *Step) error {
	if err := e.Journal.Save(); err != nil {
		return err
	}
	if e.Hooks.BeforeStep != nil {
		if err := e.Hooks.BeforeStep(s.name); err != nil {
			return err
		}
	}
	e.logf("step %s", s.name)
	if err := s.run(ctx, step); err != nil {
		return err
	}
	e.Journal.step(s.name).Done = true
	if err := e.Journal.Save(); err != nil {
		return err
	}
	if e.Hooks.AfterStep != nil {
		return e.Hooks.AfterStep(s.name)
	}
	return nil
}

func (e *Engine) fail(ctx context.Context, name string, cause error) error {
	if errors.Is(cause, ErrCrash) {
		return cause
	}
	e.Journal.LastError = fmt.Sprintf("%s: %v", name, cause)
	e.logf("step %s failed, undoing the move: %v", name, cause)
	undoCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), undoTimeout)
	defer cancel()
	if err := e.abort(undoCtx); err != nil {
		return errors.Join(
			fmt.Errorf("step %s: %w", name, cause),
			fmt.Errorf("undo was incomplete, run abort again: %w", err),
		)
	}
	return fmt.Errorf("step %s failed and the move was undone: %w", name, cause)
}

func (e *Engine) cut(name string) int64 {
	if e.Hooks.CutStream == nil {
		return 0
	}
	return e.Hooks.CutStream(name)
}
