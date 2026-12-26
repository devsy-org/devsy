package workspacemove

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"time"
)

const (
	removalTries = 10
	inspectGrace = 30 * time.Second
)

func (e *Engine) removeOwned(ctx context.Context, kind, name string) error {
	j := e.Journal
	if !j.Target.Exists(ctx, kind, name) {
		return nil
	}
	owner, err := ownerOf(ctx, j.Target, kind, name)
	if err != nil {
		return err
	}
	if owner != j.ID {
		return fmt.Errorf("%s %s on %s does not belong to this move", kind, name, j.Target.Name)
	}
	args := []string{kind, "rm", name}
	if kind == kindContainer {
		args = []string{"rm", "-f", name}
	}
	return removeWithRetry(
		ctx,
		j.Target,
		args,
		func() bool { return j.Target.Exists(ctx, kind, name) },
	)
}

func ownerOf(ctx context.Context, host Host, kind, name string) (string, error) {
	format := `{{with .Labels}}{{index . "` + LabelMoveID + `"}}{{end}}`
	if kind == kindContainer {
		format = `{{index .Config.Labels "` + LabelMoveID + `"}}`
	}
	return host.Run(ctx, kind, "inspect", "--format", format, name)
}

func removeWithRetry(ctx context.Context, host Host, args []string, present func() bool) error {
	var err error
	for range removalTries {
		if _, err = host.Run(ctx, args...); err == nil || !present() {
			return nil
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(time.Second):
		}
	}
	return err
}

func (e *Engine) stopSource(ctx context.Context, _ *Step) error {
	j := e.Journal
	for _, c := range j.Containers {
		if !c.WasRunning {
			continue
		}
		if _, err := j.Source.Run(ctx, "stop", c.ID); err != nil {
			return err
		}
	}
	now, err := Fingerprint(ctx, j.Source, j.Selector)
	if err != nil {
		return err
	}
	if now != j.Fingerprint {
		return errors.New(
			"the workspace's containers or mounts changed after the move was planned; start the move again",
		)
	}
	return nil
}

func (e *Engine) createNetworks(ctx context.Context, _ *Step) error {
	j := e.Journal
	for _, n := range j.Networks {
		if err := e.removeOwned(ctx, kindNetwork, n.Name); err != nil {
			return err
		}
		args := []string{
			kindNetwork,
			argCreate,
			"--driver",
			n.Driver,
			argLabel,
			LabelMoveID + "=" + j.ID,
		}
		if n.Internal {
			args = append(args, "--internal")
		}
		for _, key := range carriedLabels(n.Labels) {
			args = append(args, argLabel, key+"="+n.Labels[key])
		}
		if _, err := j.Target.Run(ctx, append(args, n.Name)...); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) createContainers(ctx context.Context, _ *Step) error {
	for _, c := range e.Journal.Containers {
		if err := e.removeOwned(ctx, kindContainer, c.Name); err != nil {
			return err
		}
		if err := e.createContainer(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) createContainer(ctx context.Context, c ContainerPlan) error {
	if e.Journal.KeepImages {
		return e.createExact(ctx, c)
	}
	target := e.Journal.Target
	if _, err := target.Run(ctx, c.CreateArgs...); err != nil {
		return err
	}
	for _, attachment := range c.Networks[min(1, len(c.Networks)):] {
		args := []string{kindNetwork, "connect"}
		for _, alias := range attachment.Aliases {
			args = append(args, "--alias", alias)
		}
		if _, err := target.Run(ctx, append(args, attachment.Name, c.Name)...); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) startOrder() []ContainerPlan {
	var order []ContainerPlan
	for _, c := range e.Journal.Containers {
		if c.WasRunning {
			order = append(order, c)
		}
	}
	sort.SliceStable(
		order,
		func(a, b int) bool { return order[a].HasHealth && !order[b].HasHealth },
	)
	return order
}

func (e *Engine) startTarget(ctx context.Context, _ *Step) error {
	for _, c := range e.startOrder() {
		if _, err := e.Journal.Target.Run(ctx, "start", c.Name); err != nil {
			return err
		}
		if e.Journal.KeepImages {
			if err := e.repeatDeletes(ctx, c); err != nil {
				return err
			}
		}
	}
	return nil
}

func (e *Engine) repeatDeletes(ctx context.Context, c ContainerPlan) error {
	pair, err := e.clients()
	if err != nil {
		return err
	}
	defer pair.Close()
	return e.applyDeletes(ctx, pair.source, c)
}

func (e *Engine) checkTarget(ctx context.Context, _ *Step) error {
	if err := waitHealthy(ctx, e.Journal.Target, e.startOrder(), e.healthTimeout()); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(2 * time.Second):
	}
	if err := waitHealthy(ctx, e.Journal.Target, e.startOrder(), time.Second); err != nil {
		return fmt.Errorf("did not stay up: %w", err)
	}
	for _, name := range sortedKeys(e.VerifyCommands) {
		if _, err := e.Journal.Target.Run(
			ctx,
			"exec",
			name,
			"sh",
			"-c",
			e.VerifyCommands[name],
		); err != nil {
			return fmt.Errorf("check in %s failed: %w", name, err)
		}
	}
	return nil
}

func waitHealthy(
	ctx context.Context,
	host Host,
	containers []ContainerPlan,
	timeout time.Duration,
) error {
	deadline := time.Now().Add(timeout)
	bounded, cancel := context.WithDeadline(ctx, deadline.Add(inspectGrace))
	defer cancel()
	for {
		pending, err := unhealthy(bounded, host, containers)
		if err != nil || pending == "" {
			return err
		}
		if time.Now().After(deadline) {
			return errors.New(pending)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func unhealthy(ctx context.Context, host Host, containers []ContainerPlan) (string, error) {
	const format = "{{.State.Running}} {{if .State.Health}}{{.State.Health.Status}}" +
		"{{else}}none{{end}} {{.RestartCount}}"
	pending := ""
	for _, c := range containers {
		status, err := host.Run(ctx, "inspect", "--format", format, c.Name)
		if err != nil {
			return "", err
		}
		if status != "true healthy 0" && status != "true none 0" {
			pending = fmt.Sprintf("%s on %s is %q", c.Name, host.Name, status)
		}
	}
	return pending, nil
}
