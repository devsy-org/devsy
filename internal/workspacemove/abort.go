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
	if j.State == StateFinished {
		return fmt.Errorf("move %s is finished; the copy on %s is gone", j.ID, j.Source.Name)
	}
	var errs []error
	errs = append(errs, e.removeHelpers(ctx, j.Target), e.removeHelpers(ctx, j.Source))
	errs = append(errs, e.removeTargetWithRetry(ctx))
	if j.attempted("stop-source") {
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
		if _, unreachable := e.Journal.Target.Run(ctx, "version", "--format", "{{.Server.Version}}"); unreachable != nil {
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
	j := e.Journal
	var errs []error
	filter := "label=" + LabelMoveID + "=" + j.ID
	if ids, err := j.Target.Run(ctx, "ps", "-a", "-q", "--filter", filter); err != nil {
		errs = append(errs, err)
	} else if ids != "" {
		_, err := j.Target.Run(ctx, append([]string{"rm", "-f"}, strings.Fields(ids)...)...)
		errs = append(errs, err)
	}
	if names, err := j.Target.Run(ctx, "network", "ls", "-q", "--filter", filter); err != nil {
		errs = append(errs, err)
	} else if names != "" {
		_, err := j.Target.Run(ctx, append([]string{"network", "rm"}, strings.Fields(names)...)...)
		errs = append(errs, err)
	}
	if names, err := j.Target.Run(ctx, "volume", "ls", "-q", "--filter", filter); err != nil {
		errs = append(errs, err)
	} else if names != "" {
		_, err := j.Target.Run(ctx, append([]string{"volume", "rm"}, strings.Fields(names)...)...)
		errs = append(errs, err)
	}
	if j.done("preflight") {
		for _, b := range j.Binds {
			if j.attempted("copy-bind:" + b.Source) {
				errs = append(errs, e.removeBind(ctx, b))
			}
		}
	}
	for _, c := range j.Containers {
		if !j.KeepImages && j.Target.Exists(ctx, "image", c.MoveImage) {
			_, err := j.Target.Run(ctx, "rmi", c.MoveImage)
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
		running = append(running, c)
	}
	for i := range running {
		running[i].Name = running[i].ID
	}
	timeout := e.HealthTimeout
	if timeout == 0 {
		timeout = 90 * time.Second
	}
	if err := waitHealthy(ctx, j.Source, running, timeout); err != nil {
		errs = append(errs, fmt.Errorf("the original did not come back healthy: %w", err))
	}
	for _, c := range j.Containers {
		if !j.KeepImages && j.Source.Exists(ctx, "image", c.MoveImage) {
			_, err := j.Source.Run(ctx, "rmi", c.MoveImage)
			errs = append(errs, err)
		}
	}
	return errs
}

func (e *Engine) Finish(ctx context.Context) error {
	j := e.Journal
	if j.State != StateMoved {
		return fmt.Errorf("move %s is %s; only a completed move can be finished", j.ID, j.State)
	}
	unlock, err := j.Lock()
	if err != nil {
		return err
	}
	defer unlock()
	if err := waitHealthy(ctx, j.Target, e.startOrder(), 5*time.Second); err != nil {
		return fmt.Errorf("the copy on %s is not healthy, keeping the original: %w", j.Target.Name, err)
	}
	for _, c := range j.Containers {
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
	var errs []error
	for _, c := range j.Containers {
		_, err := j.Source.Run(ctx, "rm", "-f", c.ID)
		errs = append(errs, err)
	}
	for _, v := range j.Volumes {
		_, err := j.Source.Run(ctx, "volume", "rm", v.Name)
		errs = append(errs, err)
	}
	for _, n := range j.Networks {
		_, err := j.Source.Run(ctx, "network", "rm", n.Name)
		errs = append(errs, err)
	}
	for _, c := range j.Containers {
		if !j.KeepImages {
			_, err := j.Source.Run(ctx, "rmi", c.MoveImage)
			errs = append(errs, err)
		}
	}
	if err := errors.Join(errs...); err != nil {
		_ = j.Save()
		return err
	}
	j.State = StateFinished
	return j.Save()
}
