package docker

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

// Exec runs a command in the session's running workspace. A timeout kills the
// docker exec client only. The process can keep running inside the container,
// so callers must reclaim the session after a timeout. Exit codes 125, 126
// and 127 can come from Docker itself; treat them as "could not run" where
// that distinction matters.
func (p *Provider) Exec(
	ctx context.Context, pool, sessionID string, req provider.ExecRequest,
) (provider.ExecResult, error) {
	if err := checkPool(ctx, pool); err != nil {
		return provider.ExecResult{}, err
	}
	root, err := p.poolRoot(pool)
	if err != nil {
		return provider.ExecResult{}, err
	}
	if !session.OwnsID(pool, sessionID) {
		return provider.ExecResult{}, provider.ErrInvalidSession
	}
	if err := provider.CheckExec(req); err != nil {
		return provider.ExecResult{}, err
	}
	id, err := p.execWorkspace(ctx, scope{pool: pool, session: sessionID}, root)
	if err != nil {
		return provider.ExecResult{}, err
	}
	return p.runExec(ctx, id, req)
}

func (p *Provider) execWorkspace(ctx context.Context, s scope, root string) (string, error) {
	unlock, err := p.locks.lock(ctx, s.session)
	if err != nil {
		return "", err
	}
	defer unlock()
	found, err := p.findAll(ctx, kinds[:1], s)
	if err != nil {
		return "", err
	}
	for _, r := range found {
		if got := r.Labels[provider.LabelRoot]; got != root {
			return "", rootMismatch(s.pool, root, got)
		}
	}
	i := slices.IndexFunc(found, func(r provider.Resource) bool {
		return r.Labels[provider.LabelRole] == provider.RoleWorkspace
	})
	if i < 0 {
		return "", provider.ErrNotFound
	}
	id := found[i].UID
	return id, p.requireRunning(ctx, id)
}

const runningFormat = "{{.State.Running}}"

func (p *Provider) requireRunning(ctx context.Context, id string) error {
	raw, err := p.docker.Run(ctx, nounContainer, "inspect", "--format", runningFormat, "--", id)
	if err != nil {
		return err
	}
	switch strings.TrimSpace(string(raw)) {
	case "true":
		return nil
	case "false":
		return provider.ErrNotRunning
	default:
		return errors.New("docker inspect returned an unexpected running state")
	}
}

func (p *Provider) runExec(
	ctx context.Context, id string, req provider.ExecRequest,
) (provider.ExecResult, error) {
	runner, ok := p.docker.(StreamRunner)
	if !ok {
		return provider.ExecResult{}, errors.New("docker runner does not support streaming output")
	}
	runCtx, cancel := context.WithTimeout(ctx, provider.ClampExecTimeout(req.Timeout))
	defer cancel()
	limits := StreamLimits{
		Stdout: provider.ClampExecOutputCap(req.MaxStdout),
		Stderr: provider.ClampExecOutputCap(req.MaxStderr),
	}
	result, err := runner.RunStream(runCtx, limits, execArgs(id, req)...)
	if err := ctx.Err(); err != nil {
		return provider.ExecResult{}, err
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		result.TimedOut = true
		return result, nil
	}
	return result, err
}

func execArgs(id string, req provider.ExecRequest) []string {
	args := []string{"exec"}
	for _, name := range slices.Sorted(maps.Keys(req.Env)) {
		args = append(args, "-e", name+"="+req.Env[name])
	}
	args = append(args, "--", id)
	if len(req.Unset) != 0 {
		args = append(args, "env")
		for _, name := range req.Unset {
			args = append(args, "-u", name)
		}
		args = append(args, "--")
	}
	return append(args, req.Argv...)
}
