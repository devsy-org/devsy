package daemon

import (
	"context"
	"errors"
	"sync"

	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/pkg/pool/egress/channel"
	"github.com/devsy-org/devsy/pkg/pool/egress/events"
	"github.com/devsy-org/devsy/pkg/pool/engine"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

type eventChannels struct {
	*channel.Hub
	backend Backend
	writer  events.Sink
}

func (c eventChannels) Open(s session.Session) (_ engine.SessionChannel, err error) {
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
	go func() { sink.done <- recorder.Run(ctx) }()
	opened := false
	defer func() {
		if !opened {
			defer func() { err = errors.Join(err, sink.Close()) }()
			err = errors.Join(err, c.CloseSession(s.ID, sink))
		}
	}()
	ch, err := c.backend.OpenEventsChannel(c.Hub, s.Pool, s.ID, sink)
	if err != nil {
		return nil, err
	}
	opened = true
	return ch, nil
}

type recordingSink struct {
	*events.Recorder
	stop     context.CancelFunc
	done     chan error
	once     sync.Once
	closeErr error
}

func (s *recordingSink) Close() error {
	s.once.Do(func() {
		s.stop()
		s.closeErr = <-s.done
	})
	return s.closeErr
}
