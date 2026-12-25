package daemon

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/egress/events"
	"github.com/devsy-org/devsy/internal/pool/engine"
	"github.com/devsy-org/devsy/internal/pool/session"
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
	remover, ok := c.backend.(eventsDirRemover)
	if !ok {
		return ch, nil
	}
	return cleanedChannel{SessionChannel: ch, remove: func() error {
		return remover.RemoveEventsDir(s.Pool, s.ID)
	}}, nil
}

type eventsDirRemover interface {
	RemoveEventsDir(pool, sessionID string) error
}

type cleanedChannel struct {
	engine.SessionChannel
	remove func() error
}

func (c cleanedChannel) Close() error {
	err := c.SessionChannel.Close()
	if removeErr := c.remove(); removeErr != nil {
		slog.Warn("could not remove a pool event socket directory")
	}
	return err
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
