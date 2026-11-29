package providertest

import (
	"context"
	"errors"
	"slices"

	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

type execOutcome struct {
	result provider.ExecResult
	err    error
}

// QueueExec scripts the next command outcome, after validation and lookup.
// Unscripted commands succeed with no output.
func (f *Fake) QueueExec(result provider.ExecResult, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	result.Stdout = slices.Clone(result.Stdout)
	result.Stderr = slices.Clone(result.Stderr)
	f.execs = append(f.execs, execOutcome{result: result, err: err})
}

// Exec implements provider.Provider, simulating a workspace without Docker.
func (f *Fake) Exec(
	ctx context.Context, pool, id string, req provider.ExecRequest,
) (provider.ExecResult, error) {
	var result provider.ExecResult
	if err := checkExec(ctx, pool, id, req); err != nil {
		return result, err
	}
	runCtx, cancel := context.WithTimeout(ctx, provider.ClampExecTimeout(req.Timeout))
	defer cancel()
	err := f.run(runCtx, Call{Method: MethodExec, Pool: pool, Session: id}, func() error {
		var err error
		result, err = f.execLocked(pool, id)
		return err
	})
	if err := ctx.Err(); err != nil {
		return provider.ExecResult{}, err
	}
	if errors.Is(runCtx.Err(), context.DeadlineExceeded) {
		result.TimedOut, err = true, nil
	}
	result.Stdout, result.StdoutTruncated = tail(
		result.Stdout, req.MaxStdout, result.StdoutTruncated,
	)
	result.Stderr, result.StderrTruncated = tail(
		result.Stderr,
		req.MaxStderr,
		result.StderrTruncated,
	)
	return result, err
}

func checkExec(ctx context.Context, pool, id string, req provider.ExecRequest) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !poolconfig.ValidPoolName(pool) {
		return provider.ErrInvalidPool
	}
	if !session.OwnsID(pool, id) {
		return provider.ErrInvalidSession
	}
	return provider.CheckExec(req)
}

func (f *Fake) execLocked(pool, id string) (provider.ExecResult, error) {
	r, ok := f.workspace(pool, id, true)
	if !ok {
		return provider.ExecResult{}, provider.ErrNotFound
	}
	if f.started[r.UID] == 0 {
		return provider.ExecResult{}, provider.ErrNotRunning
	}
	if len(f.execs) == 0 {
		return provider.ExecResult{}, nil
	}
	outcome := f.execs[0]
	f.execs[0] = execOutcome{}
	f.execs = f.execs[1:]
	return outcome.result, outcome.err
}

func tail(b []byte, limit int, truncated bool) ([]byte, bool) {
	drop := len(b) - provider.ClampExecOutputCap(limit)
	if drop > 0 {
		return slices.Clone(b[drop:]), true
	}
	return b, truncated
}
