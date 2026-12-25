//go:build !windows

package egress_test

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress"
	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	testWait     = 5 * time.Second
	refusalBound = 2 * time.Second
)

type AllowAckSuite struct {
	suite.Suite
}

func TestAllowAckSuite(t *testing.T) {
	suite.Run(t, new(AllowAckSuite))
}

type auditGate struct {
	decide   func() bool
	accepted atomic.Bool
}

func (a *auditGate) Denied(egress.Denial) {}

func (a *auditGate) Allowed(egress.Allow) bool {
	accepted := a.decide()
	a.accepted.Store(accepted)
	return accepted
}

type socketProbe struct {
	net.Conn
	beforeWrite func([]byte) (int, error)
}

func (c *socketProbe) Write(p []byte) (int, error) { return c.beforeWrite(p) }

type poolProbe struct {
	net.Listener
	write func(net.Conn, []byte) (int, error)
}

func (l poolProbe) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return &socketProbe{Conn: conn, beforeWrite: func(p []byte) (int, error) {
		return l.write(conn, p)
	}}, nil
}

type upstreamRead struct {
	got []byte
	err error
}

type tunnelProbe struct {
	client   *bufio.Reader
	accepted <-chan struct{}
	read     <-chan upstreamRead
	hello    []byte
}

func (s *AllowAckSuite) TestHelloWaitsForRecorderAndAck() {
	ctx := s.T().Context()
	recorderEntered := make(chan struct{})
	releaseRecorder := make(chan struct{})
	releaseAck := make(chan struct{})
	ackAttempt := make(chan bool, 1)
	var ackReleased atomic.Bool
	sink := &auditGate{decide: func() bool {
		close(recorderEntered)
		return awaitRelease(ctx, releaseRecorder)
	}}
	sender := s.startPool(sink, func(conn net.Conn, p []byte) (int, error) {
		ackAttempt <- sink.accepted.Load()
		if !awaitRelease(ctx, releaseAck) {
			return 0, net.ErrClosed
		}
		ackReleased.Store(true)
		return conn.Write(p)
	})
	earlyWrite := make(chan bool, 1)
	probe := s.startTunnel(sender, func() {
		earlyWrite <- !sink.accepted.Load() || !ackReleased.Load()
	})
	take(s.T(), probe.accepted)
	select {
	case <-recorderEntered:
	case <-ackAttempt:
		s.FailNow("the pool attempted an ack before calling the recorder")
	case <-time.After(testWait):
		s.FailNow("the recorder was never called")
	case <-probe.read:
		s.FailNow("upstream read before the recorder was called")
	}
	s.mustNotRead(probe.read)
	close(releaseRecorder)
	s.Require().
		True(take(s.T(), ackAttempt), "the pool attempted an ack before the recorder accepted")
	s.mustNotRead(probe.read)
	close(releaseAck)

	got := take(s.T(), probe.read)
	s.Require().NoError(got.err)
	s.Equal(probe.hello, got.got)
	s.False(take(s.T(), earlyWrite), "upstream write preceded the acknowledgement")
}

func (s *AllowAckSuite) TestRecorderRejectsHelloWithoutBreakingTheChannel() {
	sender := s.startPool(&auditGate{decide: func() bool { return false }}, nil)
	probe := s.startTunnel(sender, func() {})
	s.requireRefused(probe)
	s.True(sender.Healthy(), "a full audit window must not break the channel")
}

func (s *AllowAckSuite) TestNoAckRefusesHelloWithinBound() {
	sender := s.startPool(
		&auditGate{decide: func() bool { return true }},
		func(_ net.Conn, p []byte) (int, error) {
			return len(p), nil
		},
	)
	start := time.Now()
	probe := s.startTunnel(sender, func() {})
	s.requireRefused(probe)
	s.Less(time.Since(start), refusalBound)
	s.False(sender.Healthy())
}

func (s *AllowAckSuite) mustNotRead(read <-chan upstreamRead) {
	s.T().Helper()
	select {
	case got := <-read:
		s.FailNow("upstream read before the acknowledgement", "received %d bytes", len(got.got))
	default:
	}
}

func (s *AllowAckSuite) requireRefused(probe tunnelProbe) {
	s.T().Helper()
	_, err := probe.client.ReadByte()
	s.Require().ErrorIs(err, io.EOF, "client tunnel must close")
	take(s.T(), probe.accepted)
	got := take(s.T(), probe.read)
	s.Empty(got.got, "a refused tunnel must never write upstream")
	s.ErrorIs(got.err, io.EOF)
}

func (s *AllowAckSuite) startPool(
	sink channel.Sink, observe func(net.Conn, []byte) (int, error),
) *channel.Sender {
	s.T().Helper()
	dir, err := os.MkdirTemp("", "eack")
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "a")
	ln, err := channel.Listen(path)
	s.Require().NoError(err)
	listener := ln
	if observe != nil {
		listener = poolProbe{Listener: ln, write: observe}
	}
	server, err := channel.NewServer(sink, nil)
	s.Require().NoError(err)
	s.serve(func(ctx context.Context) error { return server.Serve(ctx, listener) })
	sender, err := channel.NewSender(channel.SenderConfig{Path: path, Retry: time.Hour})
	s.Require().NoError(err)
	s.serve(sender.Run)
	take(s.T(), server.Ready())
	s.Require().Eventually(sender.Healthy, testWait, time.Millisecond)
	return sender
}

func (s *AllowAckSuite) startTunnel(sender *channel.Sender, beforeWrite func()) tunnelProbe {
	s.T().Helper()
	hello := egress.TestClientHello(s.T(), egress.TestTunnelHost)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = ln.Close() })
	accepted := make(chan struct{})
	read := make(chan upstreamRead, 1)
	go observeUpstream(ln, len(hello), accepted, read)

	dialer := egress.NewTestLocalDialer(s.T(), func(ctx context.Context) (net.Conn, error) {
		conn, err := (&net.Dialer{}).DialContext(ctx, "tcp", ln.Addr().String())
		if err != nil {
			return nil, err
		}
		return &socketProbe{Conn: conn, beforeWrite: func(p []byte) (int, error) {
			beforeWrite()
			return conn.Write(p)
		}}, nil
	})
	proxy, err := egress.NewProxy(egress.Config{
		Bind: "127.0.0.1:0", SessionID: "test-session", Dialer: dialer,
		Recorder: sender, Healthy: sender.Healthy,
	})
	s.Require().NoError(err)
	addr, err := proxy.Listen()
	s.Require().NoError(err)
	s.serve(proxy.Serve)
	client := s.openTunnel(addr, hello)
	return tunnelProbe{client: client, accepted: accepted, read: read, hello: hello}
}

func (s *AllowAckSuite) openTunnel(addr net.Addr, hello []byte) *bufio.Reader {
	s.T().Helper()
	client, err := net.DialTimeout("tcp", addr.String(), testWait)
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = client.Close() })
	s.Require().NoError(client.SetDeadline(time.Now().Add(refusalBound)))
	host := egress.TestTunnelHost + ":443"
	_, err = io.WriteString(client, "CONNECT "+host+" HTTP/1.1\r\nHost: "+host+"\r\n\r\n")
	s.Require().NoError(err)
	r := bufio.NewReader(client)
	res, err := http.ReadResponse(r, &http.Request{Method: http.MethodConnect})
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = res.Body.Close() })
	s.Require().Equal(http.StatusOK, res.StatusCode)
	_, err = client.Write(hello)
	s.Require().NoError(err)
	return r
}

func (s *AllowAckSuite) serve(run func(context.Context) error) {
	s.T().Helper()
	ctx, cancel := context.WithCancel(s.T().Context())
	done := make(chan error, 1)
	go func() { done <- run(ctx) }()
	s.T().Cleanup(func() {
		cancel()
		s.NoError(take(s.T(), done))
	})
}

func observeUpstream(
	ln net.Listener,
	size int,
	accepted chan<- struct{},
	result chan<- upstreamRead,
) {
	conn, err := ln.Accept()
	if err != nil {
		result <- upstreamRead{err: err}
		return
	}
	defer func() { _ = conn.Close() }()
	close(accepted)
	buf := make([]byte, size)
	n, err := io.ReadFull(conn, buf)
	result <- upstreamRead{got: buf[:n], err: err}
}

func take[T any](t *testing.T, result <-chan T) T {
	t.Helper()
	select {
	case got := <-result:
		return got
	case <-time.After(testWait):
		require.FailNow(t, "timed out waiting for test event")
		var zero T
		return zero
	}
}

func awaitRelease(ctx context.Context, release <-chan struct{}) bool {
	select {
	case <-release:
		return true
	case <-ctx.Done():
		return false
	}
}
