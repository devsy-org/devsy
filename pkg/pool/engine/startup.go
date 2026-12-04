package engine

import (
	"context"

	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

// bootWorkspace releases the lock only for provider I/O. The run keeps its
// claim, and shutdown must stop startup before it can remove the workspace.
func (e *Engine) bootWorkspace(ctx context.Context, cur session.Session, spec provider.Spec) error {
	if err := e.reserveExpiry(cur); err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	e.startups[spec.Session] = cancel
	e.mu.Unlock()
	defer func() {
		e.mu.Lock()
		delete(e.startups, spec.Session)
		e.notifyRunWorkDone()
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

func (e *Engine) cancelStartups() {
	for _, cancel := range e.startups {
		cancel()
	}
}

func (e *Engine) notifyRunWorkDone() {
	if e.runWorkDone != nil {
		close(e.runWorkDone)
		e.runWorkDone = nil
	}
}

func (e *Engine) runWorkInProgress(id string) bool {
	_, starting := e.startups[id]
	return starting || e.runCleanups[id]
}

func (e *Engine) waitForRunWork(ctx context.Context) error {
	if e.runWorkDone == nil {
		e.runWorkDone = make(chan struct{})
	}
	done := e.runWorkDone
	e.mu.Unlock()
	defer e.mu.Lock()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
