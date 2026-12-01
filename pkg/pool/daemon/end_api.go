package daemon

import (
	"cmp"
	"context"
	"errors"

	"github.com/devsy-org/devsy/pkg/pool/engine"
	"github.com/devsy-org/devsy/pkg/pool/session"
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
	_ = send(s.interruptFrame(ctx, req.Session))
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

func (s *runService) interruptFrame(ctx context.Context, id string) frame {
	cur, err := s.interrupt(ctx, id)
	if errors.Is(err, engine.ErrNotEndable) {
		cur, err = s.store.Load(id)
	}
	if err != nil && !recordedJob(cur) {
		return runError(err)
	}
	return s.exit(cur)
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
