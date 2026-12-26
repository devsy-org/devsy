package providertest

import (
	"context"
	"errors"
	"slices"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

type execOutcome struct {
	result provider.ExecResult
	err    error
}

// ExecInputs returns a copy of the stdin delivered to each running command.
func (f *Fake) ExecInputs() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()
	input := slices.Clone(f.execInput)
	for i := range input {
		input[i] = slices.Clone(input[i])
	}
	return input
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
	err := f.run(ctx, Call{Method: MethodExec, Pool: pool, Session: id}, func() error {
		if err := f.checkExecWorkspace(pool, id); err != nil {
			return err
		}
		f.execInput = append(f.execInput, slices.Concat(req.Stdin))
		runCtx, cancel := context.WithTimeout(ctx, provider.ClampExecTimeout(req.Timeout))
		defer cancel()
		var err error
		result, err = f.nextExec(runCtx)
		return err
	})
	if err := ctx.Err(); err != nil {
		return provider.ExecResult{}, err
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

func (f *Fake) checkExecWorkspace(pool, id string) error {
	r, ok := f.workspace(pool, id, true)
	if !ok {
		return provider.ErrNotFound
	}
	if f.started[r.UID] == 0 {
		return provider.ErrNotRunning
	}
	return nil
}

func (f *Fake) nextExec(ctx context.Context) (provider.ExecResult, error) {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return provider.ExecResult{TimedOut: true}, nil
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
