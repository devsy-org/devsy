//go:build !windows

package channel

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/egress"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	fastRetry   = 20 * time.Millisecond
	testNetwork = "unix"
)

var (
	senderDeny = egress.Denial{
		Target: egress.Target{Host: "a.example.com", Port: 443},
		Reason: egress.NotAllowed,
	}
	senderAllow = egress.Allow{
		Target: egress.Target{Host: "b.example.com", Port: 443},
		Rule:   egress.RuleAt(0),
	}
)

type SenderSuite struct {
	suite.Suite
	dir string
}

func TestSenderSuite(t *testing.T) {
	suite.Run(t, new(SenderSuite))
}

func (s *SenderSuite) SetupTest() {
	s.dir = shortDir(s.T())
}

func (s *SenderSuite) TestNewSenderChecksItsConfig() {
	_, err := NewSender(SenderConfig{})
	s.Error(err)
	_, err = NewSender(SenderConfig{Path: "/x", Retry: -time.Second})
	s.Error(err)
	sender, err := NewSender(SenderConfig{Path: "/x"})
	s.Require().NoError(err)
	s.Equal(defaultRetry, sender.cfg.Retry)
}

func (s *SenderSuite) TestASenderIsNotHealthyUntilItHasConnected() {
	sender := s.newSender(filepath.Join(s.dir, "none.sock"))
	s.False(sender.Healthy())
	sender.Denied(senderDeny)
	s.False(sender.Allowed(senderAllow), "an allow the pool cannot get must be reported")
	s.Equal(SenderStats{Dropped: 2}, sender.Stats())
}

func (s *SenderSuite) TestRunConnectsAnnouncesReadyAndDeliversDecisions() {
	path := filepath.Join(s.dir, "a.sock")
	env := startServer(s.T(), path)
	sender := s.runSender(path)
	select {
	case <-env.server.Ready():
	case <-time.After(waitFor):
		s.Fail("the pool never saw ready")
	}
	s.Require().True(sender.Healthy())
	sender.Denied(senderDeny)
	s.True(sender.Allowed(senderAllow))
	s.Eventually(func() bool {
		d, a := env.sink.counts()
		return d == 1 && a == 1
	}, waitFor, waitTick)
	env.sink.mu.Lock()
	defer env.sink.mu.Unlock()
	s.Equal(senderDeny, env.sink.denials[0])
	s.Equal(senderAllow, env.sink.allows[0])
	s.Equal(SenderStats{Sent: 2}, sender.Stats())
}

func (s *SenderSuite) TestReadyIsWrittenOnlyAfterTheSenderIsHealthy() {
	synctest.Test(s.T(), func(t *testing.T) {
		sender, err := NewSender(SenderConfig{Path: filepath.Join(s.dir, "ready-write.sock")})
		require.NoError(t, err)
		defer sender.Interrupt()
		local, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		sender.dialer = func(context.Context) (net.Conn, error) { return local, nil }
		require.False(t, sender.Healthy())

		done := make(chan struct{})
		go func() {
			sender.reconnect(t.Context())
			close(done)
		}()
		synctest.Wait() // The ready write is blocked until the peer reads it.
		require.True(t, sender.Healthy())
		reader := bufio.NewReader(peer)
		readPipeReadyVersion(t, reader)
		require.Equal(t, Event{Kind: KindReady}, readPipeEvent(t, reader))
		<-done
		require.True(t, sender.Healthy())
	})
}

func (s *SenderSuite) TestFailedReadyWriteLeavesSenderUnhealthy() {
	sender := s.newSender(filepath.Join(s.dir, "unused.sock"))
	local, peer := net.Pipe()
	s.Require().NoError(peer.Close())
	sender.dialer = func(context.Context) (net.Conn, error) { return local, nil }
	sender.reconnect(s.T().Context())
	s.False(sender.Healthy())
	s.Nil(sender.current())
}

func (s *SenderSuite) TestADecisionThatCannotBeEncodedIsDroppedButStaysHealthy() {
	path := filepath.Join(s.dir, "a.sock")
	startServer(s.T(), path)
	sender := s.runSender(path)
	s.waitHealthy(sender, true)
	sender.Denied(egress.Denial{Target: senderDeny.Target, Reason: "made_up"})
	s.Equal(SenderStats{Dropped: 1}, sender.Stats())
	s.True(sender.Healthy())
}

func (s *SenderSuite) TestOneSendToAnUnreachablePoolMakesItUnhealthy() {
	path := filepath.Join(s.dir, "a.sock")
	env := startServer(s.T(), path)
	sender := s.runSender(path)
	s.waitHealthy(sender, true)
	env.stop()

	s.False(sender.Allowed(senderAllow))
	s.False(sender.Healthy(), "the first lost decision must stop the proxy serving")
	s.Equal(SenderStats{Dropped: 1}, sender.Stats())
}

// logBuffer is a log sink that the sender's goroutines and the test can both use.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *logBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *logBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func (s *SenderSuite) TestAStaleConnectionIsReplacedAndTheLineIsResent() {
	path := filepath.Join(s.dir, "a.sock")
	first := startServer(s.T(), path)
	logs := &logBuffer{}
	sender := s.newSender(path)
	sender.cfg.Logger = slog.New(slog.NewTextHandler(logs, nil))
	s.startSender(sender)
	s.waitHealthy(sender, true)
	// Healthy is set when the connection is installed, before the ready line is
	// written. If the pool's drain closes the connection before that write, the
	// sender turns unhealthy and drops a decision until Run redials.
	s.waitForSignal(first.server.Ready(), "the first pool never saw ready")
	first.stop()
	second := startServer(s.T(), path)

	sender.Denied(senderDeny)
	received := s.Eventually(func() bool {
		d, _ := second.sink.counts()
		return d == 1
	}, waitFor, waitTick, "the new pool receives the line")
	if !s.Equal(SenderStats{Sent: 1}, sender.Stats()) || !received {
		s.T().Logf("sender log:\n%s", logs.String())
	}
	s.True(sender.Healthy())
	select {
	case <-second.server.Ready():
	case <-time.After(waitFor):
		s.Fail("the new pool never saw ready")
	}
}

// failConn is a connection to a pool that accepts the dial but cannot take a
// write, which is a failure that does not mean the pool is gone.
type failConn struct {
	net.Conn
	fail *atomic.Bool
	err  error
}

func (c failConn) Write(p []byte) (int, error) {
	if c.fail.Load() {
		return len(p), c.err
	}
	return len(p), nil
}

func (failConn) SetWriteDeadline(time.Time) error { return nil }

func failingSender(s *SenderSuite, redialWorks bool) *Sender {
	var broken, working atomic.Bool
	broken.Store(true)
	sender := s.newSender(filepath.Join(s.dir, "unused.sock"))
	sender.dialer = func(context.Context) (net.Conn, error) {
		if redialWorks {
			return failConn{Conn: s.pipe(), fail: &working}, nil
		}
		return nil, errors.New("dial failed")
	}
	writeErr := &net.OpError{
		Op: "write", Net: testNetwork,
		Addr: &net.UnixAddr{Name: sender.cfg.Path, Net: testNetwork},
		Err:  errors.New(senderAllow.Host + " " + senderDeny.Host),
	}
	conn := failConn{Conn: s.pipe(), fail: &broken, err: writeErr}
	state := &senderConn{Conn: conn, done: make(chan struct{}), pending: make(map[uint64]chan bool)}
	s.Require().True(sender.install(s.T().Context(), state))
	return sender
}

func (s *SenderSuite) TestAFailedResendMakesItUnhealthy() {
	sender := failingSender(s, false)
	sender.Denied(senderDeny)
	s.False(sender.Healthy())
	s.Equal(SenderStats{Dropped: 1}, sender.Stats())
}

func (s *SenderSuite) TestAResentDenialOnANewConnectionKeepsItHealthy() {
	sender := failingSender(s, true)
	sender.Denied(senderDeny)
	s.True(sender.Healthy())
	s.Equal(SenderStats{Sent: 1}, sender.Stats())
}

func (s *SenderSuite) TestWriterWaitTimeoutKeepsDenialReplacement() {
	synctest.Test(s.T(), func(t *testing.T) {
		sender, err := NewSender(SenderConfig{Path: "unused"})
		require.NoError(t, err)
		defer sender.Interrupt()
		old, closedPeer := net.Pipe()
		require.NoError(t, closedPeer.Close())
		require.True(
			t,
			sender.install(t.Context(), &senderConn{Conn: old, done: make(chan struct{})}),
		)

		next, peer := net.Pipe()
		defer func() { _ = peer.Close() }()
		require.NoError(t, peer.SetReadDeadline(time.Now().Add(waitFor)))
		reader := bufio.NewReader(peer)
		dialing, releaseDial := make(chan struct{}), make(chan struct{})
		sender.dialer = func(ctx context.Context) (net.Conn, error) {
			close(dialing)
			select {
			case <-releaseDial:
				return next, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		sent := make(chan struct{})
		go func() {
			sender.Denied(senderDeny)
			close(sent)
		}()
		<-dialing
		allow := startAllow(sender, senderAllow)
		synctest.Wait()
		close(releaseDial)
		readPipeReadyVersion(t, reader)
		require.Equal(t, Event{Kind: KindReady}, readPipeEvent(t, reader))
		synctest.Wait()
		replacement := sender.current()
		require.NotNil(t, replacement)
		require.Same(t, next, replacement.Conn)

		require.False(t, <-allow)
		require.Same(t, replacement, sender.current())
		require.Equal(t, Event{Kind: KindDeny, Denial: senderDeny}, readPipeEvent(t, reader))
		<-sent
		require.True(t, sender.Healthy())
		require.Equal(t, SenderStats{Sent: 1, Dropped: 1}, sender.Stats())
	})
}

func readPipeReadyVersion(t *testing.T, reader *bufio.Reader) {
	t.Helper()
	raw, err := reader.ReadString('\n')
	require.NoError(t, err)
	require.Equal(t, `{"t":"ready","proto":2}`+"\n", raw)
}

func readPipeEvent(t *testing.T, reader *bufio.Reader) Event {
	t.Helper()
	raw, err := reader.ReadBytes('\n')
	require.NoError(t, err)
	ev, err := Decode(raw)
	require.NoError(t, err)
	return ev
}

func (s *SenderSuite) TestRunBringsItBackWhenThePoolReturns() {
	path := filepath.Join(s.dir, "a.sock")
	sender := s.runSender(path)
	s.False(sender.Healthy(), "no pool yet")

	env := startServer(s.T(), path)
	s.waitHealthy(sender, true)
	sender.Allowed(senderAllow)
	s.Eventually(func() bool {
		_, a := env.sink.counts()
		return a == 1
	}, waitFor, waitTick)

	env.stop()
	sender.Allowed(senderAllow)
	s.waitHealthy(sender, false)
	again := startServer(s.T(), path)
	s.waitHealthy(sender, true)
	select {
	case <-again.server.Ready():
	case <-time.After(waitFor):
		s.Fail("the new pool never saw ready")
	}
}

func (s *SenderSuite) TestRunEndsAndClosesOnCancel() {
	path := filepath.Join(s.dir, "a.sock")
	startServer(s.T(), path)
	sender := s.newSender(path)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- sender.Run(ctx) }()
	s.waitHealthy(sender, true)
	cancel()
	select {
	case err := <-done:
		s.NoError(err)
	case <-time.After(waitFor):
		s.Fail("Run did not end")
	}
	s.False(sender.Healthy())
	sender.Denied(senderDeny)
	s.Equal(1, sender.Stats().Dropped)
}

// blockConn is a pool connection whose writes stall once block is set, until
// the connection is closed.
type blockConn struct {
	net.Conn
	block   *atomic.Bool
	entered chan struct{}
	closed  chan struct{}
	once    sync.Once
}

func newBlockConn(block *atomic.Bool) *blockConn {
	return &blockConn{block: block, entered: make(chan struct{}, 1), closed: make(chan struct{})}
}

func (c *blockConn) Write(p []byte) (int, error) {
	if !c.block.Load() {
		return len(p), nil
	}
	select {
	case c.entered <- struct{}{}:
	default:
	}
	<-c.closed
	return 0, net.ErrClosed
}

func (c *blockConn) Read([]byte) (int, error) {
	<-c.closed
	return 0, net.ErrClosed
}

func (*blockConn) SetWriteDeadline(time.Time) error { return nil }

func (c *blockConn) Close() error {
	c.once.Do(func() { close(c.closed) })
	return nil
}

func (s *SenderSuite) TestInterruptEndsAWriteThatTheStalledPoolHolds() {
	var block atomic.Bool
	conn := newBlockConn(&block)
	sender := s.newSender(filepath.Join(s.dir, "unused.sock"))
	sender.dialer = func(ctx context.Context) (net.Conn, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return conn, nil
	}
	sender.reconnect(s.T().Context())
	s.Require().True(sender.Healthy())
	block.Store(true)

	result := make(chan bool, 1)
	go func() { result <- sender.Allowed(senderAllow) }()
	select {
	case <-conn.entered:
	case <-time.After(waitFor):
		s.FailNow("the write never started")
	}
	started := time.Now()
	sender.Interrupt()
	select {
	case ok := <-result:
		s.False(ok, "a decision the pool never got must be reported")
	case <-time.After(waitFor):
		s.FailNow("Interrupt did not end the blocked write")
	}
	s.Less(time.Since(started), writeWait, "the wait is not the write deadline")
	s.False(sender.Healthy())
	s.Equal(SenderStats{Dropped: 1}, sender.Stats())
}

func (s *SenderSuite) TestASendAfterInterruptIsDroppedWithoutDialing() {
	var dials atomic.Int32
	var block atomic.Bool
	sender := s.newSender(filepath.Join(s.dir, "unused.sock"))
	sender.dialer = func(context.Context) (net.Conn, error) {
		dials.Add(1)
		return newBlockConn(&block), nil
	}
	sender.reconnect(s.T().Context())
	s.Require().True(sender.Healthy())
	dials.Store(0)

	sender.Interrupt()
	sender.Interrupt()
	s.False(sender.Allowed(senderAllow))
	sender.Denied(senderDeny)
	s.Equal(SenderStats{Dropped: 2}, sender.Stats())
	s.Zero(dials.Load())
}

func (s *SenderSuite) TestADroppedDecisionIsLoggedWithItsKindAndReason() {
	var out bytes.Buffer
	sender, err := NewSender(SenderConfig{
		Path:   filepath.Join(s.dir, "none.sock"),
		Logger: slog.New(slog.NewTextHandler(&out, nil)),
	})
	s.Require().NoError(err)

	s.False(sender.Allowed(senderAllow))
	sender.Denied(senderDeny)
	log := out.String()
	s.Contains(log, "egress decision dropped")
	s.Contains(log, "decision=allow")
	s.Contains(log, "decision=deny")
	s.Contains(log, `reason="channel unhealthy"`)

	out.Reset()
	sender.Interrupt()
	s.False(sender.Allowed(senderAllow))
	s.Contains(out.String(), `reason="channel interrupted"`)
}

func (s *SenderSuite) TestAFailedWriteLogsTheDecisionKind() {
	var out bytes.Buffer
	for _, kind := range []string{kindAllow, kindDeny} {
		s.Run(kind, func() {
			out.Reset()
			sender := failingSender(s, false)
			sender.cfg.Logger = slog.New(slog.NewTextHandler(&out, nil))
			reason := connectFailed
			if kind == kindAllow {
				reason = writeFailed
				sender.dialer = func(context.Context) (net.Conn, error) {
					s.Fail("allow must never redial after attempting a write")
					return nil, net.ErrClosed
				}
				s.False(sender.Allowed(senderAllow))
			} else {
				sender.dialer = func(context.Context) (net.Conn, error) {
					return nil, &net.OpError{
						Op:  "dial",
						Net: testNetwork,
						Addr: &net.UnixAddr{
							Name: sender.cfg.Path,
							Net:  testNetwork,
						},
						Err: net.ErrClosed,
					}
				}
				sender.Denied(senderDeny)
			}
			line := out.String()
			s.Contains(line, `msg="egress channel send failed" decision=`+kind+` reason=`+reason)
			s.NotContains(line, sender.cfg.Path)
			s.NotContains(line, senderAllow.Host)
			s.NotContains(line, senderDeny.Host)
		})
	}
}

func (s *SenderSuite) TestReconnectDoesNotDialAfterInterrupt() {
	sender := s.newSender(filepath.Join(s.dir, "unused.sock"))
	attempts := make(chan struct{}, 1)
	sender.dialer = func(context.Context) (net.Conn, error) {
		attempts <- struct{}{}
		return nil, net.ErrClosed
	}

	sender.Interrupt()
	sender.reconnect(s.T().Context())

	s.Empty(attempts, "reconnect dialed after Interrupt")
}

func (s *SenderSuite) TestInterruptCancelsAnInFlightSendDial() {
	sender := failingSender(s, false)
	dialStarted := make(chan struct{})
	dialErr := make(chan error, 1)
	sender.dialer = func(ctx context.Context) (net.Conn, error) {
		close(dialStarted)
		<-ctx.Done()
		dialErr <- ctx.Err()
		return nil, ctx.Err()
	}

	sent := make(chan struct{})
	go func() {
		sender.Denied(senderDeny)
		close(sent)
	}()
	s.waitForSignal(dialStarted, "the send never started dialing")

	interrupted := make(chan struct{})
	go func() {
		sender.Interrupt()
		close(interrupted)
	}()
	s.waitForSignal(interrupted, "Interrupt did not return")
	select {
	case err := <-dialErr:
		s.ErrorIs(err, context.Canceled)
	case <-time.After(waitFor):
		s.FailNow("the dial context did not end")
	}
	s.waitForSignal(sent, "the interrupted send did not return")
	s.Equal(SenderStats{Dropped: 1}, sender.Stats())
}

func (s *SenderSuite) pipe() net.Conn {
	local, remote := net.Pipe()
	s.T().Cleanup(func() {
		_ = local.Close()
		_ = remote.Close()
	})
	return local
}

func (s *SenderSuite) waitForSignal(done <-chan struct{}, message string) {
	s.T().Helper()
	select {
	case <-done:
	case <-time.After(waitFor):
		s.FailNow(message)
	}
}

func (s *SenderSuite) newSender(path string) *Sender {
	sender, err := NewSender(SenderConfig{Path: path, Retry: fastRetry})
	s.Require().NoError(err)
	return sender
}

func (s *SenderSuite) runSender(path string) *Sender {
	sender := s.newSender(path)
	s.startSender(sender)
	return sender
}

func (s *SenderSuite) startSender(sender *Sender) {
	t := s.T()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- sender.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		waitForRunStop(t, "sender", done)
	})
}

func (s *SenderSuite) waitHealthy(sender *Sender, want bool) {
	s.Eventually(func() bool { return sender.Healthy() == want }, waitFor, waitTick)
}
