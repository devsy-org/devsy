package netlimit

import (
	"context"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/pkg/log"
)

type Record struct {
	Context   string
	Workspace string
}

type Compose struct {
	Docker  Docker
	Record  Record
	Project string
}

func (c Compose) Apply(ctx context.Context, request Request, previous *State) error {
	if err := checkEngine(ctx, c.Docker); err != nil {
		return err
	}
	if previous != nil {
		request.State.Compose = previous.Compose
	}
	p, err := c.plan(ctx, request.State)
	if err != nil {
		return err
	}
	if err := p.prepare(ctx, request.Routes); err != nil {
		return err
	}
	return p.apply(ctx, request, previous)
}

func (p *composePlan) apply(ctx context.Context, request Request, previous *State) error {
	if err := p.save(); err != nil {
		return err
	}
	if err := ReplaceProxy(ctx, p.Docker, request); err != nil {
		if previous != nil {
			return errors.Join(err, previous.Save(p.Record.Context, p.Record.Workspace))
		}
		return errors.Join(err, p.discard(context.WithoutCancel(ctx)))
	}
	if err := p.confine(ctx); err != nil {
		return p.undoApply(context.WithoutCancel(ctx), err, previous)
	}
	p.warnPorts()
	return nil
}

func (p *composePlan) undoApply(ctx context.Context, failed error, previous *State) error {
	if previous != nil {
		return p.stopAfterFailure(ctx, failed)
	}
	if err := p.reopenNetworks(ctx); err != nil {
		return p.stopAfterFailure(ctx, errors.Join(failed, err))
	}
	return errors.Join(failed, p.clearEnvironments(ctx), p.discard(ctx))
}

func (c Compose) Restore(ctx context.Context, state *State) error {
	p, err := c.plan(ctx, state)
	if err == nil {
		err = p.restore(ctx)
	}
	if err != nil {
		return p.stopAfterFailure(context.WithoutCancel(ctx), err)
	}
	p.warnPorts()
	return nil
}

func (p *composePlan) restore(ctx context.Context) error {
	routes, err := proxyRoutes(ctx, p.Docker, p.state)
	if err != nil {
		return err
	}
	if err := p.prepare(ctx, routes); err != nil {
		return err
	}
	if err := p.save(); err != nil {
		return err
	}
	return p.confine(ctx)
}

func (c Compose) Lift(ctx context.Context, state *State) error {
	p, err := c.plan(ctx, state)
	if err != nil {
		return err
	}
	if err := p.openAndForget(ctx); err != nil {
		return p.undoLift(context.WithoutCancel(ctx), err)
	}
	if err := Discard(context.WithoutCancel(ctx), c.Docker, state); err != nil {
		log.Warnf("remove the Compose project's network proxy: %v", err)
	}
	return nil
}

func (p *composePlan) openAndForget(ctx context.Context) error {
	for i := range p.members {
		m := &p.members[i]
		m.edited = m.original != nil
	}
	if err := p.clearEnvironments(ctx); err != nil {
		return err
	}
	if err := p.reopenNetworks(ctx); err != nil {
		return err
	}
	return Forget(p.Record.Context, p.Record.Workspace)
}

func (p *composePlan) undoLift(ctx context.Context, failed error) error {
	current, err := p.plan(ctx, p.state)
	if err == nil {
		err = current.restore(ctx)
	}
	if err == nil {
		err = p.resetStoppedEnv(ctx)
	}
	if err != nil {
		return p.stopAfterFailure(ctx, errors.Join(failed, err))
	}
	return failed
}

func (p *composePlan) resetStoppedEnv(ctx context.Context) error {
	var env map[string]string
	for i := range p.members {
		m := &p.members[i]
		if !m.cleared || m.State.Running {
			continue
		}
		if env == nil {
			env = p.state.Environment()
		}
		shell := rootShell{docker: p.Docker, id: m.ID}
		work := func() error { return shell.writeEnvironment(ctx, env) }
		if err := p.runStopped(ctx, m.ID, work); err != nil {
			return m.wrap(err)
		}
	}
	return nil
}

func (p *composePlan) save() error {
	return p.state.Save(p.Record.Context, p.Record.Workspace)
}

func (p *composePlan) discard(ctx context.Context) error {
	return errors.Join(
		Forget(p.Record.Context, p.Record.Workspace),
		Discard(ctx, p.Docker, p.state),
	)
}

func (p *composePlan) confine(ctx context.Context) error {
	env := p.state.Environment()
	for i := range p.members {
		m := &p.members[i]
		wanted := endpoints{p.state.Network(): {Aliases: m.aliases}}
		networks := containerNetworks{docker: p.Docker, id: m.ID}
		if err := networks.set(ctx, m.NetworkSettings.Networks, wanted); err != nil {
			return m.wrap(err)
		}
		if m.State.Running {
			m.edited = true
			if err := (rootShell{docker: p.Docker, id: m.ID}).writeEnvironment(
				ctx,
				env,
			); err != nil {
				return m.wrap(err)
			}
		}
	}
	return nil
}

func (p *composePlan) reopenNetworks(ctx context.Context) error {
	var allErr error
	for i := range p.members {
		m := &p.members[i]
		if m.original != nil {
			allErr = errors.Join(allErr, m.wrap(p.reopenMemberNetworks(ctx, m)))
		}
	}
	return allErr
}

func (p *composePlan) reopenMemberNetworks(ctx context.Context, m *composeMember) error {
	found, err := inspect(ctx, p.Docker, m.ID)
	if err != nil {
		return err
	}
	networks := containerNetworks{docker: p.Docker, id: m.ID}
	return networks.set(ctx, found.NetworkSettings.Networks, m.original)
}

func (p *composePlan) clearEnvironments(ctx context.Context) error {
	var allErr error
	for i := range p.members {
		m := &p.members[i]
		if m.edited {
			allErr = errors.Join(allErr, m.wrap(p.clearMemberEnvironment(ctx, m)))
		}
	}
	return allErr
}

func (p *composePlan) clearMemberEnvironment(ctx context.Context, m *composeMember) error {
	m.cleared = true
	unset := func() error { return Unset(ctx, p.Docker, m.ID) }
	if m.State.Running {
		return unset()
	}
	return p.runStopped(ctx, m.ID, unset)
}

func (p *composePlan) runStopped(ctx context.Context, id string, work func() error) error {
	if _, err := p.Docker.Run(ctx, nil, "start", id); err != nil {
		return fmt.Errorf("start temporarily to change its proxy settings: %w", err)
	}
	workErr := work()
	_, stopErr := p.Docker.Run(context.WithoutCancel(ctx), nil, "stop", id)
	return errors.Join(workErr, stopErr)
}

func (p *composePlan) stopAfterFailure(ctx context.Context, cause error) error {
	ids, err := p.serviceIDs(ctx)
	if err == nil && len(ids) != 0 {
		err = p.stop(ctx, ids)
	}
	if err != nil {
		return errors.Join(
			cause,
			fmt.Errorf("could not stop Compose project %s: %w", p.Project, err),
		)
	}
	return fmt.Errorf("Compose project %s was stopped because its limit could not be restored: %w",
		p.Project, cause)
}

func (p *composePlan) stop(ctx context.Context, ids []string) error {
	_, err := p.Docker.Run(ctx, nil, append([]string{"stop"}, ids...)...)
	if err == nil {
		return nil
	}
	running, listErr := p.serviceIDs(ctx)
	if listErr != nil {
		return errors.Join(err, listErr)
	}
	if len(running) == 0 {
		return nil
	}
	_, killErr := p.Docker.Run(ctx, nil, append([]string{"kill"}, running...)...)
	if killErr != nil {
		return errors.Join(err, killErr)
	}
	return nil
}
