package docker

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

// Exec runs a command in the session's running workspace and requires a local
// Docker daemon with a Unix socket.
// Cancellation and timeout close the attachment. Neither guarantees the
// in-container process has stopped. Callers must reclaim the workspace to
// stop any remaining process.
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
	if err := p.checkLocalDaemon(ctx); err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return provider.ExecResult{}, ctxErr
		}
		return provider.ExecResult{}, unsupportedEgress(err)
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
	if req.UseContextDeadline {
		return runner.RunStream(ctx, id, execStreamRequest(req))
	}
	runCtx, cancel := context.WithTimeout(ctx, provider.ClampExecTimeout(req.Timeout))
	defer cancel()
	result, err := runner.RunStream(runCtx, id, execStreamRequest(req))
	if err := ctx.Err(); err != nil {
		return provider.ExecResult{}, err
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		result.TimedOut, result.ExitCode = true, 0
		return result, nil
	}
	return result, err
}

func execStreamRequest(req provider.ExecRequest) StreamRequest {
	out := StreamRequest{
		Argv: req.Argv, MaxStdout: provider.ClampExecOutputCap(req.MaxStdout),
		MaxStderr: provider.ClampExecOutputCap(req.MaxStderr),
		Stdin:     req.Stdin,
		Output:    req.Output,
	}
	for _, name := range slices.Sorted(maps.Keys(req.Env)) {
		out.Env = append(out.Env, name+"="+req.Env[name])
	}
	if len(req.Unset) != 0 {
		out.Argv = withUnsets(req)
	}
	return out
}

func withUnsets(req provider.ExecRequest) []string {
	args := []string{"env"}
	for _, name := range req.Unset {
		args = append(args, "-u", name)
	}
	return append(append(args, "--"), req.Argv...)
}
