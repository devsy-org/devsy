package daemon

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/devsy-org/devsy/internal/pool/engine"
)

const sweepInterval = 5 * time.Second

type sweepClock interface {
	Now() time.Time
	Wait(context.Context, time.Duration)
}

type wallSweepClock struct{}

func (wallSweepClock) Now() time.Time { return time.Now() }

func (wallSweepClock) Wait(ctx context.Context, delay time.Duration) {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
	case <-timer.C:
	}
}

type servingSweep struct {
	clock sweepClock
	pass  func(context.Context) (time.Time, error)
}

func (s servingSweep) start(ctx context.Context, next time.Time) func() {
	ctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.loop(ctx, next)
	}()
	return func() {
		cancel()
		<-done
	}
}

func (s servingSweep) loop(ctx context.Context, next time.Time) {
	for ctx.Err() == nil {
		delay := sweepInterval
		if !next.IsZero() {
			delay = min(delay, next.Sub(s.clock.Now()))
		}
		s.clock.Wait(ctx, delay)
		if ctx.Err() != nil {
			return
		}
		next = s.runPass(ctx)
	}
}

func (s servingSweep) runPass(ctx context.Context) time.Time {
	next, err := s.pass(ctx)
	if err != nil && ctx.Err() == nil {
		slog.WarnContext(ctx, "pool sweep failed; will retry", "cause", sweepFailureCause(err))
	}
	return next
}

// Sweep errors can wrap paths and backend output, so log only fixed categories.
func sweepFailureCause(err error) string {
	switch {
	case errors.Is(err, engine.ErrAuditFailed):
		return "audit_write"
	case errors.Is(err, context.DeadlineExceeded):
		return "cleanup_deadline"
	case errors.Is(err, engine.ErrForeignPool):
		return "foreign_session"
	case errors.Is(err, engine.ErrRunPanic):
		return "internal_panic"
	default:
		return "sweep_error"
	}
}
