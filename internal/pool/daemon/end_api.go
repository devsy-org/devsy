package daemon

import (
	"cmp"
	"context"
	"errors"

	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/session"
)

const opEnd = "end"

func (s *runService) end(ctx context.Context, req request, send func(frame) error) {
	const interrupted = string(engine.EndInterrupted)
	if !session.ValidID(req.Session) || cmp.Or(req.Reason, interrupted) != interrupted {
		_ = send(invalidFrame("end requires a session and interrupted reason"))
		return
	}
	if cur, ok := s.recordedEnd(req.Session); ok {
		_ = send(s.exit(cur))
		return
	}
	if active := s.findActive(req.Session); active != nil {
		s.endActive(ctx, active, send)
		return
	}
	s.interruptSession(ctx, req.Session, send)
}

func (s *runService) endActive(ctx context.Context, h *history, send func(frame) error) {
	release := s.takeFollower(h)
	if release == nil {
		_ = send(followerLimitFrame())
		return
	}
	defer release()
	h.cancel()
	h.follow(ctx, func(f frame) error {
		if f.terminal() {
			return send(f)
		}
		return nil
	})
}

func (s *runService) recordedEnd(id string) (session.Session, bool) {
	cur, err := s.store.Load(id)
	return cur, err == nil && (cur.EndReason != "" || cur.State == session.StateReclaiming)
}

func (s *runService) interruptSession(ctx context.Context, id string, send func(frame) error) {
	cur, err := s.interrupt(ctx, id)
	switch {
	case errors.Is(err, engine.ErrHasOwner):
		if active := s.findActive(id); active != nil {
			s.endActive(ctx, active, send)
			return
		}
		// The owner may have finished before the second lookup.
		if recorded, ok := s.recordedEnd(id); ok {
			cur, err = recorded, nil
		}
	case errors.Is(err, engine.ErrNotEndable):
		cur, err = s.store.Load(id)
	}
	_ = send(s.interruptResult(cur, err))
}

func (s *runService) interruptResult(cur session.Session, err error) frame {
	switch {
	case err == nil,
		recordedJob(cur),
		errors.Is(err, engine.ErrReclaimIncomplete) && hasEnded(cur):
		return s.exit(cur)
	default:
		return runError(err)
	}
}

func (s *runService) findActive(id string) *history {
	var active *history
	s.active.Range(func(_, value any) bool {
		h := value.(*history)
		if h.session() != id {
			return true
		}
		active = h
		return false
	})
	return active
}
