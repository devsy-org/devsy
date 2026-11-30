package daemon

import (
	"context"

	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/pkg/pool/audit"
	"github.com/devsy-org/devsy/pkg/pool/egress/channel"
	"github.com/devsy-org/devsy/pkg/pool/egress/events"
	"github.com/devsy-org/devsy/pkg/pool/engine"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

type eventChannels struct {
	*channel.Hub
	backend Backend
	writer  *audit.Writer
}

func (c eventChannels) Open(s session.Session) (engine.SessionChannel, error) {
	recorder, err := events.New(events.Config{
		Sink:    c.writer,
		Session: s.ID,
		Actor:   envelope.Actor{Kind: envelope.ActorSystem, ID: "pool"},
	})
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithCancel(context.Background())
	sink := &recordingSink{Recorder: recorder, stop: stop, done: make(chan error, 1)}
	ch, err := c.backend.OpenEventsChannel(c.Hub, s.Pool, s.ID, sink)
	if err != nil {
		stop()
		return nil, err
	}
	go func() { sink.done <- recorder.Run(ctx) }()
	return ch, nil
}

type recordingSink struct {
	*events.Recorder
	stop context.CancelFunc
	done chan error
}

func (s *recordingSink) Close() error {
	s.stop()
	return <-s.done
}
