//go:build !windows

package channel

import (
	"bufio"
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
)

type ackPeer struct {
	conn net.Conn
	read *bufio.Reader
}

func (s *SenderSuite) TestAckWaitFitsInsideHelloTimeout() {
	s.Positive(ackWait)
	s.LessOrEqual(ackWait, egress.HelloTimeout/4)
}

func (s *SenderSuite) TestConcurrentAllowsReceiveTheirOwnVerdicts() {
	sender, peer := s.startAckPeer()
	const allows = 12
	results := make(map[int]<-chan bool)
	for i := range allows {
		allow := senderAllow
		allow.Port += i
		results[allow.Port] = startAllow(sender, allow)
	}
	var wire []Event
	for range allows {
		ev := s.readPeer(peer)
		s.Require().Equal(KindAllow, ev.Kind)
		wire = append(wire, ev)
	}
	for _, ev := range wire {
		_, err := peer.conn.Write(encodeAck(ev.Seq, ev.Allow.Port%2 == 0))
		s.Require().NoError(err)
	}
	for port, result := range results {
		s.Equal(port%2 == 0, s.allowResult(result), "port %d", port)
	}
	s.True(sender.Healthy(), "a recorder refusal must not break the channel")
	s.Equal(SenderStats{Sent: allows, Rejected: allows / 2}, sender.Stats())
}

func (s *SenderSuite) TestAnOutOfOrderAckFailsBothWaiters() {
	sender, peer := s.startAckPeer()
	first := startAllow(sender, senderAllow)
	s.readPeer(peer)
	second := startAllow(sender, senderAllow)
	ev := s.readPeer(peer)
	_, err := peer.conn.Write(encodeAck(ev.Seq, true))
	s.Require().NoError(err)
	s.False(s.allowResult(first))
	s.False(s.allowResult(second))
	s.False(sender.Healthy())
}

func (s *SenderSuite) TestADuplicateAckCannotAcceptTheNextWaiter() {
	sender, peer := s.startAckPeer()
	first := startAllow(sender, senderAllow)
	ev := s.readPeer(peer)
	_, err := peer.conn.Write(encodeAck(ev.Seq, true))
	s.Require().NoError(err)
	s.Require().True(s.allowResult(first))

	second := startAllow(sender, senderAllow)
	s.readPeer(peer)
	_, err = peer.conn.Write(encodeAck(ev.Seq, true))
	s.Require().NoError(err)
	s.False(s.allowResult(second))
	s.False(sender.Healthy())
}

func (s *SenderSuite) TestInvalidAcksFailClosed() {
	for name, raw := range map[string]string{
		"unknown ID":  `{"t":"ack","seq":9,"verdict":"accept"}` + "\n",
		"extra field": `{"t":"ack","seq":1,"verdict":"accept","extra":true}` + "\n",
		"wrong kind":  string(encodeReady(true)),
		"oversize":    strings.Repeat("a", MaxLine) + "\n",
	} {
		s.Run(name, func() {
			sender, peer := s.startAckPeer()
			var log bytes.Buffer
			sender.cfg.Logger = slog.New(slog.NewTextHandler(&log, nil))
			started := time.Now()
			result := startAllow(sender, senderAllow)
			s.readPeer(peer)
			deadline := started.Add(3 * ackWait / 4)
			s.Require().NoError(peer.conn.SetDeadline(deadline))
			// The final byte can meet the close on an oversized frame.
			_, _ = peer.conn.Write([]byte(raw))
			_, err := peer.conn.Read(make([]byte, 1))
			s.Require().ErrorIs(err, io.EOF, "the peer must close before the ack timeout")
			s.False(s.allowResult(result))
			s.Less(time.Since(started), ackWait)
			s.False(sender.Healthy())
			s.Contains(log.String(), "level=WARN")
			s.Contains(log.String(), "decision=allow reason=ack_protocol")
		})
	}
}

func (s *SenderSuite) TestAckTimeoutRefusesAndClearsPending() {
	sender, peer := s.startAckPeer()
	var log bytes.Buffer
	sender.cfg.Logger = slog.New(slog.NewTextHandler(&log, nil))
	conn := sender.current()
	result := startAllow(sender, senderAllow)
	ev := s.readPeer(peer)
	select {
	case ok := <-result:
		s.False(ok)
	case <-time.After(ackWait + time.Second):
		s.FailNow("allow exceeded its acknowledgement budget")
	}
	s.False(sender.Healthy())
	s.Empty(conn.pending)
	s.Contains(log.String(), "decision=allow reason=ack_timeout")
	_, err := peer.conn.Write(encodeAck(ev.Seq, true))
	s.Error(err, "a reply after timeout cannot reach any waiter")
}

func (s *SenderSuite) TestWriterWaitTimeoutKeepsPendingAllow() {
	sender, peer := s.startAckPeer()
	var log bytes.Buffer
	sender.cfg.Logger = slog.New(slog.NewTextHandler(&log, nil))
	conn := sender.current()

	// Keep both in-flight allows alive past the waiting allow's deadline.
	ctx, cancel := context.WithTimeout(s.T().Context(), waitFor)
	defer cancel()
	pending, _ := startBudgetedAllow(ctx, sender)
	pendingEvent := s.readPeer(peer)
	writer, writing := startBudgetedAllow(ctx, sender)
	s.waitForSignal(writing, "allow did not take the writer slot")

	s.False(sender.Allowed(senderAllow))
	s.Require().Same(conn, sender.current())
	s.True(sender.Healthy())
	select {
	case <-conn.done:
		s.FailNow("writer wait timeout closed a connection that it never used")
	default:
	}

	_, err := peer.conn.Write(encodeAck(pendingEvent.Seq, true))
	s.Require().NoError(err)
	s.True(s.allowResult(pending))
	writerEvent := s.readPeer(peer)
	_, err = peer.conn.Write(encodeAck(writerEvent.Seq, true))
	s.Require().NoError(err)
	s.True(s.allowResult(writer))
	s.Contains(log.String(), "decision=allow reason=writer_wait_timeout")
	s.Contains(log.String(), "level=WARN")
	s.Equal(SenderStats{Sent: 2, Dropped: 1}, sender.Stats())
}

func (s *SenderSuite) TestInterruptRefusesWhileWaitingForAck() {
	sender, peer := s.startAckPeer()
	result := startAllow(sender, senderAllow)
	s.readPeer(peer)
	start := time.Now()
	sender.Interrupt()
	s.False(s.allowResult(result))
	s.Less(time.Since(start), ackWait)
	s.False(sender.Healthy())
}

func (s *SenderSuite) TestReconnectRefusesAnOldWaiter() {
	sender, oldPeer := s.startAckPeer()
	oldResult := startAllow(sender, senderAllow)
	oldEvent := s.readPeer(oldPeer)
	newPeer := s.connectAckPeer(sender)
	s.False(s.allowResult(oldResult))
	s.True(sender.Healthy(), "the old waiter must not close the replacement")

	result := startAllow(sender, senderAllow)
	ev := s.readPeer(newPeer)
	s.Equal(oldEvent.Seq, ev.Seq, "IDs are scoped to their connection")
	_, err := newPeer.conn.Write(encodeAck(ev.Seq, true))
	s.Require().NoError(err)
	s.True(s.allowResult(result))
}

func (s *SenderSuite) TestWaitAckRefusesAcceptanceFromReplacedConnection() {
	sender, peer := s.startAckPeer()
	old := sender.current()
	reply, stale := sender.queue(old, 1)
	s.Require().NotNil(reply)
	s.Require().False(stale)
	_, err := peer.conn.Write(encodeAck(1, true))
	s.Require().NoError(err)

	ctx, cancel := context.WithTimeout(s.T().Context(), waitFor)
	defer cancel()
	pause := &ackPauseContext{
		Context: ctx,
		chosen:  make(chan struct{}),
		resume:  make(chan struct{}),
	}
	result := make(chan bool, 1)
	go func() { result <- sender.waitAck(pause, old, reply) }()
	s.waitForSignal(pause.chosen, "waitAck did not select the accept reply")
	s.connectAckPeer(sender)
	close(pause.resume)

	s.False(s.allowResult(result))
	s.True(sender.Healthy(), "the old waiter must leave the replacement open")
}

func (s *SenderSuite) TestPeerCloseRefusesPendingAllow() {
	sender, peer := s.startAckPeer()
	var log bytes.Buffer
	sender.cfg.Logger = slog.New(slog.NewTextHandler(&log, nil))
	result := startAllow(sender, senderAllow)
	s.readPeer(peer)
	s.Require().NoError(peer.conn.Close())
	s.False(s.allowResult(result))
	s.False(sender.Healthy())
	s.Contains(log.String(), "decision=allow reason=ack_connection_lost")
}

func (s *SenderSuite) TestPendingAllowLimitRefusesWithoutSending() {
	sender, _ := s.startAckPeer()
	conn := sender.current()
	for i := range maxPending {
		sender.queue(conn, uint64(i+1))
	}
	s.False(sender.Allowed(senderAllow))
	s.True(sender.Healthy())
	s.Equal(SenderStats{Dropped: 1}, sender.Stats())
}

func (s *SenderSuite) startAckPeer() (*Sender, ackPeer) {
	sender := s.newSender("unused")
	s.T().Cleanup(sender.Interrupt)
	return sender, s.connectAckPeer(sender)
}

func (s *SenderSuite) connectAckPeer(sender *Sender) ackPeer {
	local, remote := net.Pipe()
	s.T().Cleanup(func() {
		_ = remote.Close()
		_ = local.Close()
	})
	s.Require().NoError(remote.SetDeadline(time.Now().Add(waitFor)))
	peer := ackPeer{conn: remote, read: bufio.NewReader(remote)}
	sender.dialer = func(_ context.Context) (net.Conn, error) { return local, nil }
	done := make(chan error, 1)
	ctx := s.T().Context()
	go func() {
		if !sender.takeWriter(ctx) {
			done <- net.ErrClosed
			return
		}
		defer sender.releaseWriter()
		_, err := sender.connect(ctx)
		done <- err
	}()
	readPipeReadyVersion(s.T(), peer.read)
	s.Require().Equal(KindReady, s.readPeer(peer).Kind)
	s.Require().NoError(<-done)
	s.Require().True(sender.Healthy())
	return peer
}

func (s *SenderSuite) readPeer(peer ackPeer) Event {
	s.T().Helper()
	raw, err := peer.read.ReadBytes('\n')
	s.Require().NoError(err)
	ev, err := Decode(raw)
	s.Require().NoError(err)
	return ev
}

func (s *SenderSuite) allowResult(result <-chan bool) bool {
	s.T().Helper()
	select {
	case ok := <-result:
		return ok
	case <-time.After(waitFor):
		s.FailNow("allow did not finish")
		return false
	}
}

func startAllow(sender *Sender, allow egress.Allow) <-chan bool {
	result := make(chan bool, 1)
	go func() { result <- sender.Allowed(allow) }()
	return result
}

func startBudgetedAllow(ctx context.Context, sender *Sender) (<-chan bool, <-chan struct{}) {
	result := make(chan bool, 1)
	writing := make(chan struct{})
	go func() {
		if !sender.takeWriter(ctx) {
			result <- false
			return
		}
		close(writing)
		conn, reply := sender.sendAllow(ctx, sender.current(), senderAllow, false)
		sender.releaseWriter()
		result <- reply != nil && sender.waitAck(ctx, conn, reply)
	}()
	return result, writing
}

type ackPauseContext struct {
	context.Context
	chosen chan struct{}
	resume chan struct{}
}

func (c *ackPauseContext) Deadline() (time.Time, bool) {
	// This is first called after waitAck has selected the buffered reply.
	select {
	case <-c.chosen:
	default:
		close(c.chosen)
	}
	select {
	case <-c.resume:
	case <-c.Done():
	}
	return c.Context.Deadline()
}
