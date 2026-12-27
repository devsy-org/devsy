//go:build !windows

package channel

import (
	"bufio"
	"context"
	"log/slog"
	"net"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/stretchr/testify/require"
)

func (s *SenderSuite) TestQueuedDenialTimesOutWhileAnEarlierSendReplacesItsConnection() {
	synctest.Test(s.T(), func(t *testing.T) {
		logs := &logBuffer{}
		sender, err := NewSender(SenderConfig{
			Path:   "queued-denial.sock",
			Logger: slog.New(slog.NewTextHandler(logs, nil)),
		})
		require.NoError(t, err)
		defer sender.Interrupt()
		old, stalled := net.Pipe()
		defer func() { _ = stalled.Close() }()
		require.True(t, sender.install(t.Context(), &senderConn{
			Conn: old,
			done: make(chan struct{}),
		}))

		next, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		sender.dialer = func(ctx context.Context) (net.Conn, error) {
			select {
			case <-time.After(1750 * time.Millisecond):
				return next, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}

		first := timedDenial(sender, senderDeny)
		synctest.Wait()
		expiring := senderDeny
		expiring.Host = "expires.example.com"
		queued := timedDenial(sender, expiring)
		synctest.Wait()

		// Let the old write time out and the replacement dial nearly exhaust
		// its budget. Then stall both the ready line and the denial write.
		time.Sleep(5500 * time.Millisecond)
		reader := bufio.NewReader(peer)
		readPipeReadyVersion(t, reader)
		require.Equal(t, Event{Kind: KindReady}, readPipeEvent(t, reader))

		time.Sleep(time.Second)
		remaining := senderDeny
		remaining.Host = "kept.example.com"
		last := timedDenial(sender, remaining)
		synctest.Wait()
		time.Sleep(750 * time.Millisecond)
		require.Equal(t, Event{Kind: KindDeny, Denial: senderDeny}, readPipeEvent(t, reader))
		require.Equal(t, Event{Kind: KindDeny, Denial: remaining}, readPipeEvent(t, reader))

		require.Equal(t, 7250*time.Millisecond, <-first, "the earlier send keeps its writer slot")
		require.Equal(t, time.Second, <-queued, "the queued denial expires on time")
		require.Equal(t, 750*time.Millisecond, <-last, "the unexpired denial follows")
		require.Equal(t, SenderStats{Sent: 2, Dropped: 1}, sender.Stats())
		require.Contains(t, logs.String(), "decision=deny reason=writer_wait_timeout")
		require.NotContains(t, logs.String(), expiring.Host)
		require.True(t, sender.Healthy())
	})
}

type unsignaledWriterDeadline struct {
	context.Context
	at time.Time
}

func (ctx unsignaledWriterDeadline) Deadline() (time.Time, bool) { return ctx.at, true }

func (s *SenderSuite) TestDenialCannotTakeWriterAfterDeadlineBeforeCancellation() {
	logs := &logBuffer{}
	sender, err := NewSender(SenderConfig{
		Path:   "deadline.sock",
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	})
	s.Require().NoError(err)
	s.T().Cleanup(sender.Interrupt)
	ctx := unsignaledWriterDeadline{Context: s.T().Context(), at: time.Now().Add(-time.Second)}

	s.Require().NoError(ctx.Err())
	s.False(sender.takeDenialWriter(ctx))
	s.Equal(SenderStats{Dropped: 1}, sender.Stats())
	s.Contains(logs.String(), "decision=deny reason=writer_wait_timeout")
	s.Empty(sender.writer, "the expired denial released the slot")
}

func (s *SenderSuite) TestReconnectUsesConnectionInstalledByDenial() {
	synctest.Test(s.T(), func(t *testing.T) {
		sender, err := NewSender(SenderConfig{Path: "reconnect-denial.sock"})
		require.NoError(t, err)
		defer sender.Interrupt()
		local, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		dialing, proceed := make(chan struct{}), make(chan struct{})
		var dials atomic.Int32
		sender.dialer = func(ctx context.Context) (net.Conn, error) {
			if dials.Add(1) != 1 {
				return nil, net.ErrClosed
			}
			close(dialing)
			select {
			case <-proceed:
				return local, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}

		sent := timedDenial(sender, senderDeny)
		synctest.Wait()
		require.Empty(t, sent, "the denial must still hold the writer")
		select {
		case <-dialing:
		default:
			t.Fatal("the denial never reached its dialer")
		}

		reconnected := make(chan struct{})
		go func() {
			defer close(reconnected)
			sender.reconnect(t.Context())
		}()
		synctest.Wait()
		select {
		case <-reconnected:
			t.Fatal("reconnect returned before the denial released the writer")
		default:
		}
		close(proceed)

		reader := bufio.NewReader(peer)
		readPipeReadyVersion(t, reader)
		require.Equal(t, Event{Kind: KindReady}, readPipeEvent(t, reader))
		require.Equal(t, Event{Kind: KindDeny, Denial: senderDeny}, readPipeEvent(t, reader))
		<-sent
		<-reconnected
		require.Equal(t, int32(1), dials.Load())
		require.True(t, sender.Healthy())
		require.Equal(t, SenderStats{Sent: 1}, sender.Stats())
	})
}

func timedDenial(sender *Sender, denial egress.Denial) <-chan time.Duration {
	elapsed := make(chan time.Duration, 1)
	go func() {
		start := time.Now()
		sender.Denied(denial)
		elapsed <- time.Since(start)
	}()
	return elapsed
}
