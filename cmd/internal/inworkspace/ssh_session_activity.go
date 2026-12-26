package inworkspace

import (
	"context"
	"fmt"
	"sync"
	"time"

	agentd "github.com/devsy-org/devsy/internal/daemon/agent"
	"github.com/devsy-org/devsy/pkg/log"
)

const sessionActivityLinger = 5 * time.Second

type activityStarter func(context.Context, time.Duration) (context.Context, func(), error)

type sessionActivity struct {
	enabled bool
	start   activityStarter
	lost    func(error)
	mu      sync.Mutex
	closed  bool
	release func()
}

func (a *sessionActivity) follow(ctx context.Context, detached time.Duration) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.enabled || a.closed {
		return nil
	}
	if detached > sessionActivityLinger {
		a.stopLocked()
		return nil
	}
	if detached > 0 || a.release != nil {
		return nil
	}
	workCtx, stop, err := a.start(ctx, agentd.DefaultActivityInterval)
	if err != nil {
		return fmt.Errorf("register SSH activity: %w", err)
	}
	unwatch := context.AfterFunc(workCtx, func() { a.lost(context.Cause(workCtx)) })
	a.release = func() {
		unwatch()
		stop()
	}
	return nil
}

func (a *sessionActivity) close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.stopLocked()
	a.closed = true
}

func (a *sessionActivity) stopLocked() {
	if a.release != nil {
		a.release()
		a.release = nil
	}
}

type waitingNoter interface {
	noteWaiting(time.Duration)
}

type sessionPresence struct {
	mu          sync.Mutex
	detachedFor func() time.Duration
	files       waitingNoter
	activity    *sessionActivity
}

func (p *sessionPresence) note(ctx context.Context) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()
	waiting := p.detachedFor()
	p.files.noteWaiting(waiting)
	if err := p.activity.follow(ctx, waiting); err != nil {
		log.Warnf("%v", err)
	}
	return waiting
}
