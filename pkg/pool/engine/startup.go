package engine

import (
	"context"
	"errors"

	"github.com/devsy-org/devsy/pkg/pool/provider"
)

type workspaceStartup struct {
	cancel context.CancelFunc
	done   chan struct{}
}

// bootWorkspace releases the lock only for provider I/O. The run keeps its
// claim, and shutdown must stop startup before it can remove the workspace.
func (e *Engine) bootWorkspace(ctx context.Context, spec provider.Spec) error {
	ctx, cancel := context.WithCancel(ctx)
	start := workspaceStartup{cancel: cancel, done: make(chan struct{})}
	e.startups[spec.Session] = start
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.startups, spec.Session)
		close(start.done)
		cancel()
	}()
	if err := e.provider.Spawn(ctx, spec); err != nil {
		return err
	}
	opts := provider.StartOptions{Policy: e.recordPolicy(len(spec.Egress.Config.Egress.Allow))}
	if err := e.provider.Start(ctx, spec.Pool, spec.Session, opts); err != nil {
		return err
	}
	return ctx.Err()
}

func (e *Engine) stopWorkspaceStartups(ctx context.Context) error {
	if len(e.startups) == 0 {
		return nil
	}
	starts := make([]workspaceStartup, 0, len(e.startups))
	for _, start := range e.startups {
		start.cancel()
		starts = append(starts, start)
	}
	e.mu.Unlock()
	defer e.mu.Lock()
	for _, start := range starts {
		select {
		case <-start.done:
		case <-ctx.Done():
			return errors.Join(ctx.Err(), ErrReclaimIncomplete)
		}
	}
	return nil
}
