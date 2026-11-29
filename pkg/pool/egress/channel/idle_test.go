//go:build !windows

package channel

import (
	"context"
	"net"
	"path/filepath"
	"time"
)

func (s *SenderSuite) TestFirstAllowAfterIdleCloseIsRecordedOnce() {
	path := filepath.Join(s.dir, "idle.sock")
	sink := &sinkStub{}
	env := startServerWithIdle(s.T(), path, sink, 200*time.Millisecond)
	sender := s.newSender(path)
	s.T().Cleanup(sender.Interrupt)
	sender.reconnect(s.T().Context())
	s.Require().True(sender.Healthy())
	s.waitForSignal(env.server.Ready(), "server did not see ready")
	s.awaitIdleEOF(sender)

	s.True(sender.Allowed(senderAllow))
	_, allows := sink.counts()
	s.Equal(1, allows)
	s.Equal(SenderStats{Sent: 1}, sender.Stats())
}

func (s *SenderSuite) TestIdleReconnectBudgetBoundsDialAndReady() {
	for _, stage := range []string{"dial", "ready"} {
		s.Run(stage, func() {
			sender := s.closedIdleSender()
			local := s.pipe()
			deadlines := make(chan time.Time, 1)
			sender.dialer = func(ctx context.Context) (net.Conn, error) {
				deadline, _ := ctx.Deadline()
				deadlines <- deadline
				if stage == "ready" {
					return local, nil
				}
				<-ctx.Done()
				return nil, ctx.Err()
			}
			started := time.Now()
			select {
			case ok := <-startAllow(sender, senderAllow):
				s.False(ok)
			case <-time.After(ackWait + ackWait/2):
				s.FailNow("reconnect exceeded the allow budget")
			}
			s.Require().Len(deadlines, 1, "must dial exactly once before sending")
			s.WithinDuration(started.Add(ackWait), <-deadlines, 100*time.Millisecond)
			s.False(sender.Healthy())
			s.Equal(SenderStats{Dropped: 1}, sender.Stats())
		})
	}
}

func (s *SenderSuite) TestInterruptCancelsIdleAllowReconnect() {
	sender := s.closedIdleSender()
	started := make(chan struct{})
	canceled := make(chan error, 1)
	sender.dialer = func(ctx context.Context) (net.Conn, error) {
		close(started)
		<-ctx.Done()
		canceled <- ctx.Err()
		return nil, ctx.Err()
	}
	result := startAllow(sender, senderAllow)
	s.waitForSignal(started, "idle reconnect did not dial")
	sender.Interrupt()
	s.False(s.allowResult(result))
	s.ErrorIs(<-canceled, context.Canceled)
	s.False(sender.Healthy())
}

func (s *SenderSuite) closedIdleSender() *Sender {
	sender, peer := s.startAckPeer()
	s.Require().NoError(peer.conn.Close())
	s.awaitIdleEOF(sender)
	return sender
}

func (s *SenderSuite) awaitIdleEOF(sender *Sender) {
	conn := sender.current()
	s.Require().NotNil(conn)
	s.Require().Eventually(func() bool {
		sender.mu.Lock()
		defer sender.mu.Unlock()
		return conn.readEOF
	}, waitFor, waitTick)
	s.True(sender.Healthy())
}
