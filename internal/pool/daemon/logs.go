package daemon

import (
	"context"
	"errors"

	"github.com/devsy-org/devsy/internal/pool/session"
)

const (
	opLogs          = "logs"
	codeUnavailable = "unavailable"
)

var (
	errDetached = errors.New("the client left the job running")
	errSelector = errors.New("logs requires a session or request_id")
)

func (s *runService) logs(ctx context.Context, req request, send func(frame) error) {
	id, err := s.loggedSession(req)
	switch {
	case errors.Is(err, errSelector):
		_ = send(invalidFrame(err.Error()))
		return
	case errors.Is(err, session.ErrNotFound), errors.Is(err, session.ErrInvalidKey):
		_ = send(invalidFrame(unavailableSession))
		return
	case err != nil:
		_ = send(internalFrame())
		return
	}
	if active := s.findActive(id); active != nil && !active.replayOnly() {
		s.followDuplicate(ctx, active, send)
		return
	}
	s.replayOutput(id, send)
}

func (s *runService) loggedSession(req request) (string, error) {
	switch {
	case req.Session != "" && req.RequestID == "":
		if !session.ValidID(req.Session) {
			return "", session.ErrNotFound
		}
		if s.findActive(req.Session) != nil {
			return req.Session, nil
		}
		cur, err := s.store.Load(req.Session)
		return cur.ID, err
	case req.RequestID != "" && req.Session == "":
		cur, err := s.store.LookupKey(req.RequestID)
		return cur.ID, err
	default:
		return "", errSelector
	}
}

func (s *runService) replayOutput(id string, send func(frame) error) {
	frames, err := s.outputs.load(id)
	if err != nil {
		_ = send(frame{
			Type: frameError, Code: codeUnavailable,
			Message: "no output is saved for this session; only detached jobs keep it",
		})
		return
	}
	for _, f := range frames {
		if send(f) != nil {
			return
		}
	}
}
