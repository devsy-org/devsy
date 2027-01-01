package daemon

import (
	"context"

	"github.com/google/uuid"
)

func (s *runService) serveDetached(ctx context.Context, req request, send func(frame) error) {
	if req.RequestID == "" {
		req.RequestID = uuid.NewString()
	}
	job, stopJob := context.WithCancel(ctx)
	proposed := &history{changed: make(chan struct{}), cancel: stopJob, detached: true}
	value, existing := s.active.LoadOrStore(req.RequestID, proposed)
	h, _ := value.(*history)
	report := send
	if existing {
		stopJob()
		if !h.detached {
			_ = send(invalidFrame("request ID belongs to a running job that is not detached"))
			return
		}
		report = sendExisting(send)
	} else {
		s.owners.Add(1)
		go func() {
			defer s.owners.Add(-1)
			defer stopJob()
			s.execute(job, req, h)
		}()
	}
	h.follow(ctx, func(f frame) error {
		if f.Type != frameAccepted && !f.terminal() {
			return nil
		}
		if err := report(f); err != nil {
			return err
		}
		if f.Type == frameAccepted {
			return errDetached
		}
		return nil
	})
}
