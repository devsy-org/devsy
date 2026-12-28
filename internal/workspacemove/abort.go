package workspacemove

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (j *Journal) attempted(name string) bool {
	for _, step := range j.Steps {
		if step.Name == name {
			return true
		}
	}
	return false
}

func (j *Journal) done(name string) bool {
	for _, step := range j.Steps {
		if step.Name == name {
			return step.Done
		}
	}
	return false
}

func (e *Engine) Abort(ctx context.Context) error {
	unlock, err := e.Journal.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	return e.abort(ctx)
}

func (e *Engine) abort(ctx context.Context) error {
	j := e.Journal
	if j.State == StateFinished || j.State == StateFinishing {
		return fmt.Errorf(
			"move %s is being finished; the original on %s is being deleted", j.ID, j.Source.Name,
		)
	}
	j.State = StateUndoing
	if err := j.Save(); err != nil {
		return err
	}
	var errs []error
	errs = append(errs, e.removeHelpers(ctx, j.Target), e.removeHelpers(ctx, j.Source))
	errs = append(errs, e.removeTargetWithRetry(ctx))
	if j.attempted(stepStopSource) {
		errs = append(errs, e.restoreSource(ctx)...)
	}
	if err := errors.Join(errs...); err != nil {
		_ = j.Save()
		return err
	}
	j.State = StateAborted
	return j.Save()
}

func (e *Engine) removeTargetWithRetry(ctx context.Context) error {
	var err error
	for range 10 {
		if err = errors.Join(e.removeTarget(ctx)...); err == nil {
			return nil
		}
		if _, unreachable := e.Journal.Target.Run(
			ctx,
			"version",
			"--format",
			"{{.Server.Version}}",
		); unreachable != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
	return err
}

func (e *Engine) removeTarget(ctx context.Context) []error {
	errs := []error{
		e.removeLabelled(ctx, []string{"ps", "-a", "-q"}, []string{"rm", "-f"}),
		e.removeLabelled(ctx, []string{kindNetwork, "ls", "-q"}, []string{kindNetwork, "rm"}),
		e.removeLabelled(ctx, []string{kindVolume, "ls", "-q"}, []string{kindVolume, "rm"}),
	}
	errs = append(errs, e.removeFolders(ctx)...)
	return append(errs, e.removeMoveImages(ctx, e.Journal.Target)...)
}

func (e *Engine) removeLabelled(ctx context.Context, list, remove []string) error {
	target := e.Journal.Target
	filter := "label=" + LabelMoveID + "=" + e.Journal.ID
	ids, err := target.Run(ctx, append(list, "--filter", filter)...)
	if err != nil || ids == "" {
		return err
	}
	_, err = target.Run(ctx, append(remove, strings.Fields(ids)...)...)
	return err
}

func (e *Engine) removeFolders(ctx context.Context) []error {
	j := e.Journal
	if !j.done(stepPreflight) {
		return nil
	}
	var errs []error
	if j.attempted(stepPrepare) {
		errs = append(errs, e.removeRelocated(ctx))
	}
	for _, b := range j.Binds {
		if j.attempted(stepCopyBind + b.Source) {
			errs = append(errs, e.removeBind(ctx, b))
		}
		if j.attempted(stepSetAside + b.Target) {
			errs = append(errs, e.putBack(ctx, b))
		}
	}
	return errs
}

func (e *Engine) removeRelocated(ctx context.Context) error {
	if e.Relocation == nil {
		return errNoRelocation
	}
	return e.Relocation.Remove(ctx, e.Journal)
}

func (e *Engine) removeMoveImages(ctx context.Context, host Host) []error {
	if e.Journal.KeepImages {
		return nil
	}
	var errs []error
	for _, c := range e.Journal.Containers {
		if host.Exists(ctx, kindImage, c.MoveImage) {
			_, err := host.Run(ctx, "rmi", c.MoveImage)
			errs = append(errs, err)
		}
	}
	return errs
}

func (e *Engine) restoreSource(ctx context.Context) []error {
	j := e.Journal
	var errs []error
	var running []ContainerPlan
	for _, c := range e.startOrder() {
		if _, err := j.Source.Run(ctx, "start", c.ID); err != nil {
			errs = append(errs, err)
			continue
		}
		c.Name = c.ID
		running = append(running, c)
	}
	if err := waitHealthy(ctx, j.Source, running, e.healthTimeout()); err != nil {
		errs = append(errs, fmt.Errorf("the original did not come back healthy: %w", err))
	}
	return append(errs, e.removeMoveImages(ctx, j.Source)...)
}

func (e *Engine) Finish(ctx context.Context) error {
	j := e.Journal
	if j.State == StateFinished {
		return nil
	}
	if j.State != StateMoved && j.State != StateFinishing {
		return fmt.Errorf("move %s is %s; only a completed move can be finished", j.ID, j.State)
	}
	unlock, err := j.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := e.checkFinish(ctx); err != nil {
		return err
	}
	j.State = StateFinishing
	if err := j.Save(); err != nil {
		return err
	}
	if err := errors.Join(e.removeSource(ctx)...); err != nil {
		_ = j.Save()
		return err
	}
	j.State = StateFinished
	return j.Save()
}

func (e *Engine) checkFinish(ctx context.Context) error {
	j := e.Journal
	if err := e.checkFinishTarget(ctx); err != nil {
		return fmt.Errorf(
			"the copy on %s is not healthy, keeping the original: %w",
			j.Target.Name,
			err,
		)
	}
	for _, c := range j.Containers {
		if !j.Source.Exists(ctx, kindContainer, c.ID) {
			continue
		}
		running, err := j.Source.Run(ctx, "inspect", "--format", "{{.State.Running}}", c.ID)
		if err != nil {
			return err
		}
		if running == "true" {
			return fmt.Errorf(
				"%s was started again on %s after the move; stop it, or undo the move to keep it",
				c.Name, j.Source.Name,
			)
		}
	}
	return nil
}

func (e *Engine) checkFinishTarget(ctx context.Context) error {
	j := e.Journal
	for _, c := range j.Containers {
		owner, err := ownerOf(ctx, j.Target, kindContainer, c.Name)
		if err != nil {
			return err
		}
		if owner != j.ID {
			return fmt.Errorf("container %s does not belong to move %s", c.Name, j.ID)
		}
	}
	return waitHealthy(ctx, j.Target, e.startOrder(), 5*time.Second)
}

func (e *Engine) removeSource(ctx context.Context) []error {
	j := e.Journal
	var errs []error
	remove := func(kind, name string, args ...string) {
		if j.Source.Exists(ctx, kind, name) {
			_, err := j.Source.Run(ctx, append(args, name)...)
			errs = append(errs, err)
		}
	}
	for _, c := range j.Containers {
		remove(kindContainer, c.ID, "rm", "-f")
	}
	for _, v := range j.Volumes {
		remove(kindVolume, v.Name, kindVolume, "rm")
	}
	for _, n := range j.Networks {
		remove(kindNetwork, n.Name, kindNetwork, "rm")
	}
	return append(errs, e.removeMoveImages(ctx, j.Source)...)
}
