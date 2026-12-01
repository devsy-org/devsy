//go:build !windows

package daemon

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/pkg/pool/audit"
	"github.com/devsy-org/devsy/pkg/pool/egress"
	"github.com/devsy-org/devsy/pkg/pool/egress/channel"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/stretchr/testify/require"
)

type failedEventOpen struct {
	Backend
	path string
	fail func() error
	sink *recordingSink
}

func (b *failedEventOpen) OpenEventsChannel(
	hub *channel.Hub, _, id string, sink channel.Sink,
) (*channel.Channel, error) {
	_, err := hub.Open(id, b.path, sink)
	if err != nil {
		return nil, err
	}
	b.sink = sink.(*recordingSink)
	return nil, b.fail()
}

type eventOpenFailure struct {
	err       error
	recovered any
}

func TestEventOpenRollsBackPublishedChannel(t *testing.T) {
	openErr := errors.New("open failed after registration")
	t.Run("error", func(t *testing.T) {
		got := checkFailedEventOpen(t, func() error { return openErr })
		require.ErrorIs(t, got.err, openErr)
		require.Nil(t, got.recovered)
	})
	t.Run("panic", func(t *testing.T) {
		got := checkFailedEventOpen(t, func() error { panic(openErr) })
		require.Equal(t, openErr, got.recovered)
	})
}

func checkFailedEventOpen(t *testing.T, fail func() error) eventOpenFailure {
	t.Helper()
	f := newFixture(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, lock.Release()) })
	writer, err := auditWriter(f.cfg.Pool, f.layout, lock)
	require.NoError(t, err)
	b := &failedEventOpen{path: filepath.Join(f.b.root, "open.sock"), fail: fail}
	hub := channel.NewHub(nil)
	channels := eventChannels{Hub: hub, backend: b, writer: writer}
	s := session.Session{ID: "failed-open", Pool: testPool}
	opened := make(chan eventOpenFailure, 1)
	go func() {
		var err error
		defer func() { opened <- eventOpenFailure{err: err, recovered: recover()} }()
		_, err = channels.Open(s)
	}()
	result := receive(t, opened)
	require.NotNil(t, b.sink, "the channel must have been published before the failure")
	_, err = os.Lstat(b.path)
	require.ErrorIs(t, err, os.ErrNotExist)

	reopened, err := hub.Open(s.ID, b.path, b.sink)
	require.NoError(t, err, "the failed channel must no longer be registered")
	require.NotNil(t, reopened)
	require.False(t, b.sink.Allowed(egress.Allow{Port: 443}))
	require.Equal(t, 1, b.sink.Stats().Late, "the recorder must have completed its final flush")
	closed := make(chan error, 1)
	go func() { closed <- hub.Close() }()
	require.NoError(t, receive(t, closed))
	return result
}

func TestRecordingSinkCloseSharesTheResult(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	defer stop()
	sink := &recordingSink{stop: stop, done: make(chan error, 1)}
	defer close(sink.done)
	closed := make(chan error, 2)
	for range cap(closed) {
		go func() { closed <- sink.Close() }()
	}
	receive(t, ctx.Done())
	require.Empty(t, closed)
	flushErr := errors.New("final flush failed")
	sink.done <- flushErr
	for range cap(closed) {
		require.ErrorIs(t, receive(t, closed), flushErr)
	}
}

func TestEventOpenRejectedAsDuplicateKeepsTheExistingChannel(t *testing.T) {
	f := newFixture(t)
	lock, err := f.layout.Lock()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, lock.Release()) })
	writer, err := auditWriter(f.cfg.Pool, f.layout, lock)
	require.NoError(t, err)
	hub := channel.NewHub(nil)
	channels := eventChannels{Hub: hub, backend: f.b, writer: writer}
	s := session.Session{ID: "dup", Pool: testPool}
	first, err := channels.Open(s)
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, first.Close()) })

	_, err = channels.Open(s)
	require.Error(t, err)
	_, err = os.Lstat(filepath.Join(f.b.root, s.ID+".sock"))
	require.NoError(t, err, "the rejected open closed the channel it did not create")
}

type failingAudit struct{ err error }

func (a failingAudit) Write(audit.Event) error { return a.err }

type flushingOpen struct {
	Backend
	err error
}

func (b flushingOpen) OpenEventsChannel(
	_ *channel.Hub, _, _ string, sink channel.Sink,
) (*channel.Channel, error) {
	sink.Allowed(egress.Allow{Port: 443})
	return nil, b.err
}

func TestEventOpenFailureReportsTheFinalFlushError(t *testing.T) {
	openErr := errors.New("open failed")
	flushErr := errors.New("audit write failed")
	channels := eventChannels{
		Hub:     channel.NewHub(nil),
		backend: flushingOpen{err: openErr},
		writer:  failingAudit{err: flushErr},
	}
	ch, err := channels.Open(session.Session{ID: "flush-failure", Pool: testPool})
	require.Nil(t, ch)
	require.ErrorIs(t, err, openErr)
	require.ErrorIs(t, err, flushErr)
}
