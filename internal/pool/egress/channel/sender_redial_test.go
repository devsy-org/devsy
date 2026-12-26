//go:build !windows

package channel

import (
	"bufio"
	"context"
	"errors"
	"log/slog"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
)

// writeBudgetConn lets a fixed number of writes succeed, then fails every
// later one. A reader goroutine on the sender side blocks on the embedded pipe.
type writeBudgetConn struct {
	net.Conn
	budget atomic.Int32
}

func (c *writeBudgetConn) Write(p []byte) (int, error) {
	if c.budget.Add(-1) < 0 {
		return 0, errors.New("write failed")
	}
	return len(p), nil
}

func (*writeBudgetConn) SetWriteDeadline(time.Time) error { return nil }

// unhealthyBetweenPools leaves a sender that lost its connection and has not
// reached Run's next retry, with a second pool already listening. Run is not
// started, so nothing but the decision can redial.
func (s *SenderSuite) unhealthyBetweenPools() (*Sender, *serverEnv) {
	path := filepath.Join(s.dir, "a.sock")
	first := startServer(s.T(), path)
	sender := s.newSender(path)
	s.T().Cleanup(sender.Interrupt)
	sender.reconnect(s.T().Context())
	s.Require().True(sender.Healthy())
	s.waitForSignal(first.server.Ready(), "the first pool never saw ready")
	first.stop()
	sender.fail(sender.current())
	s.Require().False(sender.Healthy())
	return sender, startServer(s.T(), path)
}

func (s *SenderSuite) TestADenialWhileUnhealthyRedialsOnceAndIsDelivered() {
	sender, second := s.unhealthyBetweenPools()

	sender.Denied(senderDeny)
	s.Eventually(func() bool {
		d, _ := second.sink.counts()
		return d == 1
	}, waitFor, waitTick, "the new pool receives the line")
	s.Equal(SenderStats{Sent: 1}, sender.Stats())
	s.True(sender.Healthy())
	s.waitForSignal(second.server.Ready(), "the new pool never saw ready")
}

func (s *SenderSuite) TestAnAllowWhileUnhealthyRedialsOnceAndIsAcknowledged() {
	sender, second := s.unhealthyBetweenPools()

	s.True(sender.Allowed(senderAllow))
	s.Eventually(func() bool {
		_, a := second.sink.counts()
		return a == 1
	}, waitFor, waitTick, "the new pool records the allow")
	s.Equal(SenderStats{Sent: 1}, sender.Stats())
	s.True(sender.Healthy())
}

func (s *SenderSuite) TestAFailedRedialDropsEachDecisionAfterOneDial() {
	var dials atomic.Int32
	logs := &logBuffer{}
	sender := s.newSender(filepath.Join(s.dir, "unused.sock"))
	sender.cfg.Logger = slog.New(slog.NewTextHandler(logs, nil))
	sender.dialer = func(context.Context) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("dial failed")
	}

	sender.Denied(senderDeny)
	s.Equal(int32(1), dials.Load())
	s.False(sender.Allowed(senderAllow))
	s.Equal(int32(2), dials.Load())
	s.Equal(SenderStats{Dropped: 2}, sender.Stats())
	s.False(sender.Healthy())
	s.Contains(logs.String(), "egress channel reconnect failed")
}

func (s *SenderSuite) TestADenialOnARedialedConnectionIsNotRedialedAgainWhenItsWriteFails() {
	var dials atomic.Int32
	sender := s.newSender(filepath.Join(s.dir, "unused.sock"))
	sender.dialer = func(context.Context) (net.Conn, error) {
		dials.Add(1)
		conn := &writeBudgetConn{Conn: s.pipe()}
		conn.budget.Store(1)
		return conn, nil
	}

	sender.Denied(senderDeny)
	s.Equal(int32(1), dials.Load(), "one redial per decision")
	s.False(sender.Healthy())
	s.Equal(SenderStats{Dropped: 1}, sender.Stats())
}

func (s *SenderSuite) TestAnAllowOnARedialedConnectionThatIsAlreadyStaleIsNotRedialedAgain() {
	var dials atomic.Int32
	sender := s.newSender(filepath.Join(s.dir, "unused.sock"))
	sender.dialer = func(context.Context) (net.Conn, error) {
		dials.Add(1)
		return &writeBudgetConn{Conn: s.pipe()}, nil
	}
	conn := &senderConn{
		Conn:    s.pipe(),
		done:    make(chan struct{}),
		pending: make(map[uint64]chan bool),
		readEOF: true,
	}
	s.Require().True(sender.install(s.T().Context(), conn))

	got, reply := sender.sendAllow(s.T().Context(), conn, senderAllow, true)
	s.Nil(got)
	s.Nil(reply)
	s.Zero(dials.Load())
	s.Equal(SenderStats{Dropped: 1}, sender.Stats())
}

func (s *SenderSuite) TestAnAllowOnAnInstalledStaleConnectionIsStillReplacedOnce() {
	var dials atomic.Int32
	sender := s.newSender(filepath.Join(s.dir, "unused.sock"))
	sender.dialer = func(context.Context) (net.Conn, error) {
		dials.Add(1)
		conn := &writeBudgetConn{Conn: s.pipe()}
		conn.budget.Store(2)
		return conn, nil
	}
	conn := &senderConn{
		Conn:    s.pipe(),
		done:    make(chan struct{}),
		pending: make(map[uint64]chan bool),
		readEOF: true,
	}
	s.Require().True(sender.install(s.T().Context(), conn))

	got, reply := sender.sendAllow(s.T().Context(), conn, senderAllow, false)
	s.NotNil(got)
	s.NotNil(reply)
	s.Equal(int32(1), dials.Load())
	s.Equal(SenderStats{Sent: 1}, sender.Stats())
}

func (s *SenderSuite) TestTheRedialIsBoundedByTheDialWaitAndTheAckWait() {
	synctest.Test(s.T(), func(t *testing.T) {
		sender, err := NewSender(SenderConfig{Path: filepath.Join(s.dir, "redial.sock")})
		require.NoError(t, err)
		defer sender.Interrupt()
		sender.dialer = func(ctx context.Context) (net.Conn, error) {
			<-ctx.Done()
			return nil, ctx.Err()
		}

		start := time.Now()
		sender.Denied(senderDeny)
		require.Equal(t, dialWait, time.Since(start))
		require.Equal(t, SenderStats{Dropped: 1}, sender.Stats())

		start = time.Now()
		require.False(t, sender.Allowed(senderAllow))
		require.Equal(t, ackWait, time.Since(start))
		require.Equal(t, SenderStats{Dropped: 2}, sender.Stats())
	})
}

func (s *SenderSuite) TestTheDialAndTheReadyLineShareOneDialWait() {
	synctest.Test(s.T(), func(t *testing.T) {
		sender, err := NewSender(SenderConfig{Path: filepath.Join(s.dir, "redial.sock")})
		require.NoError(t, err)
		defer sender.Interrupt()
		local, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		sender.dialer = func(ctx context.Context) (net.Conn, error) {
			time.Sleep(dialWait / 2)
			return local, nil
		}

		start := time.Now()
		sender.Denied(senderDeny)
		require.Equal(t, dialWait, time.Since(start), "nobody reads the ready line")
		require.Equal(t, SenderStats{Dropped: 1}, sender.Stats())
		require.False(t, sender.Healthy())
	})
}

func (s *SenderSuite) TestARedialAndItsAckShareTheAckWait() {
	synctest.Test(s.T(), func(t *testing.T) {
		sender, err := NewSender(SenderConfig{Path: filepath.Join(s.dir, "redial.sock")})
		require.NoError(t, err)
		defer sender.Interrupt()
		local, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		go func() {
			reader := bufio.NewReader(peer)
			for {
				if _, err := reader.ReadBytes('\n'); err != nil {
					return
				}
			}
		}()
		sender.dialer = func(context.Context) (net.Conn, error) {
			time.Sleep(ackWait / 2)
			return local, nil
		}

		start := time.Now()
		require.False(t, sender.Allowed(senderAllow), "the pool never acknowledges")
		require.Equal(t, ackWait, time.Since(start))
		require.Equal(t, SenderStats{Sent: 1, Dropped: 1}, sender.Stats())
	})
}

func (s *SenderSuite) TestAnAllowWhoseWriteFailsOnARedialedConnectionIsNeverResent() {
	var dials atomic.Int32
	sender := s.newSender(filepath.Join(s.dir, "unused.sock"))
	sender.dialer = func(context.Context) (net.Conn, error) {
		dials.Add(1)
		conn := &writeBudgetConn{Conn: s.pipe()}
		conn.budget.Store(1)
		return conn, nil
	}

	s.False(sender.Allowed(senderAllow))
	s.Equal(int32(1), dials.Load())
	s.False(sender.Healthy())
	s.Equal(SenderStats{Dropped: 1}, sender.Stats())
}

func (s *SenderSuite) TestInterruptEndsARedialThatAnUnhealthySendIsWaitingOn() {
	synctest.Test(s.T(), func(t *testing.T) {
		sender, err := NewSender(SenderConfig{Path: filepath.Join(s.dir, "redial.sock")})
		require.NoError(t, err)
		defer sender.Interrupt()
		dialing := make(chan struct{})
		sender.dialer = func(ctx context.Context) (net.Conn, error) {
			close(dialing)
			<-ctx.Done()
			return nil, ctx.Err()
		}
		sent := make(chan struct{})
		go func() {
			sender.Denied(senderDeny)
			close(sent)
		}()
		<-dialing

		start := time.Now()
		sender.Interrupt()
		<-sent
		require.Zero(t, time.Since(start))
		require.Equal(t, SenderStats{Dropped: 1}, sender.Stats())
	})
}

func (s *SenderSuite) TestDecisionsAndRunShareOneRedialWhileUnhealthy() {
	synctest.Test(s.T(), func(t *testing.T) {
		sender, err := NewSender(SenderConfig{Path: filepath.Join(s.dir, "redial.sock")})
		require.NoError(t, err)
		defer sender.Interrupt()
		next, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		var dials atomic.Int32
		release := make(chan struct{})
		sender.dialer = func(ctx context.Context) (net.Conn, error) {
			dials.Add(1)
			select {
			case <-release:
				return next, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}

		sent := make(chan struct{}, 2)
		for range 2 {
			go func() {
				sender.Denied(senderDeny)
				sent <- struct{}{}
			}()
		}
		reconnected := make(chan struct{})
		go func() {
			sender.reconnect(t.Context())
			close(reconnected)
		}()
		synctest.Wait()
		require.Equal(t, int32(1), dials.Load(), "one dialer while the redial is in flight")

		close(release)
		reader := bufio.NewReader(peer)
		readPipeReadyVersion(t, reader)
		require.Equal(t, Event{Kind: KindReady}, readPipeEvent(t, reader))
		require.Equal(t, Event{Kind: KindDeny, Denial: senderDeny}, readPipeEvent(t, reader))
		require.Equal(t, Event{Kind: KindDeny, Denial: senderDeny}, readPipeEvent(t, reader))
		<-sent
		<-sent
		<-reconnected
		require.Equal(t, int32(1), dials.Load(), "no second dial after the redial installed")
		require.True(t, sender.Healthy())
		require.Same(t, next, sender.current().Conn)
		require.Equal(t, SenderStats{Sent: 2}, sender.Stats())
	})
}
