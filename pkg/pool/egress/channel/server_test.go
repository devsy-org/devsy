//go:build !windows

package channel

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/egress"
	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"
)

const (
	waitFor  = 5 * time.Second
	waitTick = 5 * time.Millisecond
)

type sinkStub struct {
	mu      sync.Mutex
	denials []egress.Denial
	allows  []egress.Allow
}

func (k *sinkStub) Denied(d egress.Denial) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.denials = append(k.denials, d)
}

func (k *sinkStub) Allowed(a egress.Allow) bool {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.allows = append(k.allows, a)
	return true
}

func (k *sinkStub) counts() (int, int) {
	k.mu.Lock()
	defer k.mu.Unlock()
	return len(k.denials), len(k.allows)
}

type serverEnv struct {
	t      *testing.T
	path   string
	sink   *sinkStub
	server *Server
	cancel context.CancelFunc
	done   chan error
	once   sync.Once
}

type ServerSuite struct {
	suite.Suite
	dir string
}

func TestServerSuite(t *testing.T) {
	suite.Run(t, new(ServerSuite))
}

func (s *ServerSuite) SetupTest() {
	s.dir = shortDir(s.T())
}

func (s *ServerSuite) TestNewServerNeedsASink() {
	_, err := NewServer(nil, nil)
	s.Error(err)
}

func (s *ServerSuite) TestListenCreatesAPrivateSocketAndNeverReplacesAPath() {
	path := filepath.Join(s.dir, "a.sock")
	ln, err := Listen(path)
	s.Require().NoError(err)
	defer func() { _ = ln.Close() }()
	info, err := os.Lstat(path)
	s.Require().NoError(err)
	s.Equal(os.ModeSocket|socketMode, info.Mode())

	_, err = Listen(path)
	s.Error(err, "a live socket")

	file := filepath.Join(s.dir, "file")
	s.Require().NoError(os.WriteFile(file, []byte("keep"), 0o600))
	_, err = Listen(file)
	s.ErrorContains(err, "already exists", "a stale file")
	kept, err := os.Stat(file)
	s.Require().NoError(err)
	s.Equal(int64(len("keep")), kept.Size())

	room := maxSocketPath - len(s.dir) - 1
	ok, err := Listen(filepath.Join(s.dir, strings.Repeat("b", room)))
	s.Require().NoError(err, "a path at the limit")
	_ = ok.Close()
	_, err = Listen(filepath.Join(s.dir, strings.Repeat("b", room+1)))
	s.ErrorContains(err, "longer than", "a path over the limit")
}

func (s *ServerSuite) TestListenRefusesADirectoryOthersCanReach() {
	open := filepath.Join(s.dir, "open")
	s.Require().NoError(os.Mkdir(open, 0o750))
	_, err := Listen(filepath.Join(open, "a.sock"))
	s.ErrorIs(err, errParentNotPrivate)
	_, err = Listen(filepath.Join(s.dir, "missing", "a.sock"))
	s.ErrorIs(err, errParentNotPrivate)
}

func (s *ServerSuite) TestListenRefusesADirectoryWithOnlyOtherBitsSet() {
	for _, mode := range []os.FileMode{0o701, 0o702, 0o704, 0o707} {
		dir := filepath.Join(s.dir, fmt.Sprintf("d%o", mode))
		s.Require().NoError(os.Mkdir(dir, 0o700))
		s.Require().NoError(os.Chmod(dir, mode))
		_, err := Listen(filepath.Join(dir, "a.sock"))
		s.ErrorIs(err, errParentNotPrivate, "mode %o", mode)
	}
}

func (s *ServerSuite) TestManyRefusedConnectionsAreClosedAndLeaveNothingTracked() {
	env := s.start()
	var held []net.Conn
	for range maxConns {
		held = append(held, s.dial(env))
	}
	for _, c := range held {
		s.write(c, string(encodeReady(true)))
	}
	const extra = 40
	for range extra {
		c, err := net.Dial("unix", env.path)
		s.Require().NoError(err)
		s.Require().NoError(c.SetReadDeadline(time.Now().Add(waitFor)))
		_, err = c.Read(make([]byte, 1))
		s.Require().ErrorIs(err, io.EOF, "a refused connection is closed by the server")
		_ = c.Close()
	}
	s.Equal(extra, env.server.Stats().Refused)
	env.server.mu.Lock()
	tracked := len(env.server.conns)
	env.server.mu.Unlock()
	s.LessOrEqual(tracked, maxConns, "refused connections are never tracked")
}

type closeObserver struct {
	net.Conn
	onClose func()
}

func (c *closeObserver) Close() error {
	c.onClose()
	return c.Conn.Close()
}

func (s *ServerSuite) TestRefusalIsCountedBeforeTheConnectionCloses() {
	srv, err := NewServer(&sinkStub{}, nil)
	s.Require().NoError(err)
	slots := make(chan struct{}, 1)
	slots <- struct{}{}
	local, remote := net.Pipe()
	s.T().Cleanup(func() { _ = remote.Close() })
	closes := 0
	refusedAtFirstClose := -1
	conn := &closeObserver{Conn: local, onClose: func() {
		if closes == 0 {
			refusedAtFirstClose = srv.Stats().Refused
		}
		closes++
	}}

	var wg sync.WaitGroup
	srv.start(conn, slots, &wg)
	wg.Wait()

	s.Equal(1, closes, "a refused connection is closed exactly once")
	s.Equal(1, refusedAtFirstClose, "a client that sees the close must already see the count")
	s.Equal(1, srv.Stats().Refused)
}

func (s *ServerSuite) TestIdleConnectionsAreClosedAndTheirSlotsReused() {
	path := filepath.Join(s.dir, "a.sock")
	sink := &sinkStub{}
	srv, err := NewServer(sink, nil)
	s.Require().NoError(err)
	srv.idle = 100 * time.Millisecond
	ln, err := Listen(path)
	s.Require().NoError(err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.Serve(ctx, ln) }()
	t := s.T()
	t.Cleanup(func() {
		cancel()
		waitForRunStop(t, "server", done)
	})

	var idle []net.Conn
	for range maxConns {
		c, err := net.Dial("unix", path)
		s.Require().NoError(err)
		s.T().Cleanup(func() { _ = c.Close() })
		idle = append(idle, c)
	}
	for _, c := range idle {
		s.Require().NoError(c.SetReadDeadline(time.Now().Add(waitFor)))
		_, err := c.Read(make([]byte, 1))
		s.ErrorIs(err, io.EOF, "the server closes an idle connection")
	}
	c, err := net.Dial("unix", path)
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = c.Close() })
	s.write(c, string(encodeReady(true)))
	s.write(c, testAllowLine)
	s.Eventually(func() bool {
		_, a := sink.counts()
		return a == 1
	}, waitFor, waitTick)
	s.Zero(srv.Stats().Refused)
}

func (s *ServerSuite) TestEventsReachTheSinkAndReadyIsReported() {
	env := s.start()
	conn := s.dial(env)
	select {
	case <-env.server.Ready():
		s.Fail("ready before the sidecar said so")
	default:
	}
	s.write(conn, string(encodeReady(true)))
	s.write(conn, `{"t":"deny","host":"a.example.com","port":443,"reason":"not_allowed"}`+"\n")
	s.write(conn, `{"t":"allow","host":"b.example.com","port":443,"rule":1,"seq":1}`+"\n")
	s.waitCounts(env, 1, 1)
	select {
	case <-env.server.Ready():
	case <-time.After(waitFor):
		s.Fail("ready was not reported")
	}
	s.Equal("a.example.com", env.sink.denials[0].Host)
	s.Equal(egress.NotAllowed, env.sink.denials[0].Reason)
	s.Equal(egress.RuleAt(1), env.sink.allows[0].Rule)
	s.Equal(ServerStats{Events: 2}, env.server.Stats())
}

func (s *ServerSuite) TestReadyRequiresCurrentProtocol() {
	for name, ready := range map[string]string{
		"missing_version": readyWithoutVersion,
		"old_version":     readyV1,
	} {
		s.Run(name, func() {
			env := s.start()
			conn := s.dial(env)
			s.write(conn, ready+"\n")
			s.write(conn, testAllowLine)
			s.write(conn, `{"t":"allow","host":"old.example.com","port":443,"seq":2}`+"\n")
			s.assertNoDecisionReply(conn)

			select {
			case <-env.server.Ready():
				s.FailNow("incompatible ready marked the pool ready")
			default:
			}
			s.Require().Eventually(func() bool {
				return env.server.Stats() == (ServerStats{Invalid: 3})
			}, waitFor, waitTick)
			select {
			case <-env.server.Mismatch():
			default:
				s.FailNow("a ready line for another version was not reported as a mismatch")
			}
			s.waitCounts(env, 0, 0)
			s.write(conn, string(encodeReady(true)))
			s.writeProbeAllow(conn)
			s.Equal(ServerStats{Events: 1, Invalid: 3}, env.server.Stats())
			s.waitCounts(env, 0, 1)
		})
	}
}

func (s *ServerSuite) TestUnhealthyReadyDoesNotAuthorizeDecisions() {
	env := s.start()
	conn := s.dial(env)
	s.write(conn, readyVersionLine+readyUnhealthy+"\n"+testAllowLine)
	s.Require().Eventually(func() bool {
		return env.server.Stats() == (ServerStats{Invalid: 2})
	}, waitFor, waitTick)
	assertStillWaiting(s.T(), env.server.Ready())
	assertStillWaiting(s.T(), env.server.Mismatch())
	s.waitCounts(env, 0, 0)

	s.write(conn, string(encodeReady(true)))
	s.writeProbeAllow(conn)
	s.waitCounts(env, 0, 1)
}

func (s *ServerSuite) TestMismatchWarningNamesBothVersions() {
	for raw, want := range map[string]string{
		readyWithoutVersion: "version is missing but this pool speaks version 2",
		readyV1:             "version is 1 but this pool speaks version 2",
	} {
		var out strings.Builder
		srv, err := NewServer(&sinkStub{}, slog.New(slog.NewTextHandler(&out, nil)))
		s.Require().NoError(err)
		ready := false
		s.Nil(srv.dispatch([]byte(raw), &ready))
		s.False(ready)
		s.Contains(out.String(), want)
		s.ErrorContains(srv.mismatchError(), want)
		select {
		case <-srv.Mismatch():
		default:
			s.FailNow("mismatch not signalled")
		}
	}
}

const testAllowLine = `{"t":"allow","host":"a.example.com","port":443,"seq":1}` + "\n"

func (s *ServerSuite) TestDecisionsBeforeReadyAreDropped() {
	env := s.start()
	conn := s.dial(env)
	s.write(conn, testAllowLine)
	s.write(conn, `{"t":"deny","host":"a.example.com","port":443,"reason":"not_allowed"}`+"\n")
	s.assertNoDecisionReply(conn)

	s.write(conn, string(encodeReady(true)))
	s.writeProbeAllow(conn)
	s.Equal(ServerStats{Events: 1, Invalid: 2}, env.server.Stats())
	s.waitCounts(env, 0, 1)
}

func (s *ServerSuite) TestReadyDoesNotAuthorizeAnotherConnection() {
	env := s.start()
	ready := s.dial(env)
	s.write(ready, string(encodeReady(true)))
	s.writeProbeAllow(ready)

	unready := s.dial(env)
	s.write(unready, testAllowLine)
	s.assertNoDecisionReply(unready)
	s.Require().Eventually(func() bool {
		return env.server.Stats() == (ServerStats{Events: 1, Invalid: 1})
	}, waitFor, waitTick)
	s.waitCounts(env, 0, 1)
}

func (s *ServerSuite) TestCurrentProtocolReportsReadyOnce() {
	env := s.start()
	conn := s.dial(env)
	s.write(conn, string(encodeReady(true))+string(encodeReady(true)))
	s.writeProbeAllow(conn)
	select {
	case <-env.server.Ready():
	default:
		s.FailNow("compatible ready did not mark the pool ready")
	}
	s.Equal(ServerStats{Events: 1}, env.server.Stats())
}

func (s *ServerSuite) TestBadLinesAreCountedAndTheStreamGoesOn() {
	env := s.start()
	conn := s.dial(env)
	s.write(conn, string(encodeReady(true)))
	huge := strings.Repeat("a", 5*MaxLine)
	s.write(conn, "garbage\n")
	s.write(conn, `{"t":"allow","host":"a.example.com","port":443,"session":"x","seq":1}`+"\n")
	s.write(conn, string(encodeAck(1, true)))
	s.write(conn, huge+"\n")
	s.write(conn, `{"t":"allow","host":"c.example.com","port":443,"seq":1}`+"\n")
	s.waitCounts(env, 0, 1)
	st := env.server.Stats()
	s.Equal(3, st.Invalid)
	s.Equal(1, st.Oversized)
	s.Equal(1, st.Events)
}

func (s *ServerSuite) TestALineWithoutANewlineIsNeverDelivered() {
	env := s.start()
	conn := s.dial(env)
	s.write(conn, string(encodeReady(true)))
	select {
	case <-env.server.Ready():
	case <-time.After(waitFor):
		s.FailNow("ready was not reported")
	}
	s.write(conn, `{"t":"allow","host":"a.example.com","port":443,"seq":1}`)
	s.Require().NoError(conn.Close())
	s.Eventually(func() bool {
		env.server.mu.Lock()
		defer env.server.mu.Unlock()
		return len(env.server.conns) == 0
	}, waitFor, waitTick)
	d, a := env.sink.counts()
	s.Zero(d + a)
}

func (s *ServerSuite) TestOnlyMaxConnsReadersRunAtOnce() {
	env := s.start()
	var conns []net.Conn
	for range maxConns {
		conns = append(conns, s.dial(env))
	}
	for _, c := range conns {
		s.write(c, string(encodeReady(true)))
	}
	extra := s.dial(env)
	s.Eventually(func() bool { return env.server.Stats().Refused == 1 }, waitFor, waitTick)
	s.Require().NoError(extra.SetReadDeadline(time.Now().Add(waitFor)))
	_, err := extra.Read(make([]byte, 1))
	s.Error(err, "the refused connection is closed")

	s.Require().NoError(conns[0].Close())
	s.Require().Eventually(func() bool { return probeAllowAck(env.path) }, waitFor, waitTick)
}

func probeAllowAck(path string) bool {
	conn, err := net.DialTimeout("unix", path, 100*time.Millisecond)
	if err != nil {
		return false
	}
	defer func() { _ = conn.Close() }()
	deadline := time.Now().Add(100 * time.Millisecond)
	raw := append(encodeReady(true), testAllowLine...)
	if err := writeLine(conn, raw, deadline); err != nil {
		return false
	}
	if err := conn.SetReadDeadline(deadline); err != nil {
		return false
	}
	reply, err := bufio.NewReader(conn).ReadSlice('\n')
	return err == nil && string(reply) == string(encodeAck(1, true))
}

func (s *ServerSuite) TestStopDeliversWhatWasAlreadySentAndEndsIdleReaders() {
	env := s.start()
	conn := s.dial(env)
	s.write(conn, string(encodeReady(true)))
	// A connection still in the accept backlog when Serve stops is never
	// read, so wait until the server has taken this one.
	select {
	case <-env.server.Ready():
	case <-time.After(waitFor):
		s.FailNow("the server did not read the ready line")
	}
	for i := range 50 {
		s.write(
			conn,
			fmt.Sprintf(`{"t":"allow","host":"a.example.com","port":443,"seq":%d}`+"\n", i+1),
		)
	}
	start := time.Now()
	stopped := make(chan struct{})
	go func() {
		env.stop()
		close(stopped)
	}()
	select {
	case <-stopped:
	case <-time.After(waitFor):
		s.Fail("Serve did not return with an idle connection open")
	}
	s.Less(time.Since(start), drainWait+time.Second)
	_, a := env.sink.counts()
	s.Equal(50, a)
}

type gatedSink struct {
	entered chan struct{}
	release chan struct{}
	decided atomic.Bool
	accept  bool
	ctx     context.Context
}

func (*gatedSink) Denied(egress.Denial) {}

func (g *gatedSink) Allowed(egress.Allow) bool {
	close(g.entered)
	select {
	case <-g.release:
		g.decided.Store(true)
		return g.accept
	case <-g.ctx.Done():
		return false
	}
}

type ackWriteProbe struct {
	net.Conn
	attempt chan bool
	sink    *gatedSink
}

func (c *ackWriteProbe) Write(raw []byte) (int, error) {
	c.attempt <- c.sink.decided.Load()
	return c.Conn.Write(raw)
}

func (s *ServerSuite) TestAckWaitsForSinkVerdict() {
	for _, accept := range []bool{true, false} {
		s.Run(fmt.Sprintf("accepted=%t", accept), func() {
			sink := &gatedSink{
				entered: make(chan struct{}), release: make(chan struct{}),
				ctx: s.T().Context(), accept: accept,
			}
			server, err := NewServer(sink, nil)
			s.Require().NoError(err)
			local, peer := net.Pipe()
			s.T().Cleanup(func() { _ = peer.Close() })
			s.Require().NoError(peer.SetDeadline(time.Now().Add(waitFor)))
			probe := &ackWriteProbe{Conn: local, attempt: make(chan bool, 1), sink: sink}
			go server.read(probe)

			s.write(peer, string(encodeReady(true)))
			s.write(peer, testAllowLine)
			s.releaseSink(sink, probe.attempt)
			raw, err := bufio.NewReader(peer).ReadBytes('\n')
			s.Require().NoError(err)
			s.True(<-probe.attempt, "ack was written before the verdict")
			ev, err := Decode(raw)
			s.Require().NoError(err)
			s.Equal(Event{Kind: KindAck, Seq: 1, Accepted: accept}, ev)
		})
	}
}

func (s *ServerSuite) releaseSink(sink *gatedSink, attempt <-chan bool) {
	s.T().Helper()
	select {
	case <-sink.entered:
	case <-attempt:
		s.FailNow("ack was written before the sink ran")
	case <-time.After(waitFor):
		s.FailNow("the sink was not called")
	}
	select {
	case <-attempt:
		s.FailNow("ack was written while the sink was blocked")
	default:
		close(sink.release)
	}
}

func (s *ServerSuite) start() *serverEnv {
	return startServer(s.T(), filepath.Join(s.dir, "a.sock"))
}

func shortDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "egc")
	require.NoError(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func startServer(t *testing.T, path string) *serverEnv {
	t.Helper()
	sink := &sinkStub{}
	env := startServerFor(t, path, sink)
	env.sink = sink
	return env
}

func startServerFor(t *testing.T, path string, sink Sink) *serverEnv {
	t.Helper()
	return startServerWithIdle(t, path, sink, defaultIdle)
}

func startServerWithIdle(t *testing.T, path string, sink Sink, idle time.Duration) *serverEnv {
	t.Helper()
	srv, err := NewServer(sink, nil)
	require.NoError(t, err)
	srv.idle = idle
	ln, err := Listen(path)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	env := &serverEnv{
		t: t, path: path, server: srv, cancel: cancel,
		done: make(chan error, 1),
	}
	go func() { env.done <- srv.Serve(ctx, ln) }()
	t.Cleanup(env.stop)
	return env
}

// stop ends the server and waits for it. It is safe to call twice.
func (e *serverEnv) stop() {
	e.once.Do(func() {
		e.cancel()
		waitForRunStop(e.t, "server", e.done)
	})
}

func waitForRunStop(t *testing.T, name string, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		require.NoError(t, err, "%s stopped with an error", name)
	case <-time.After(waitFor):
		t.Fatalf("%s did not stop", name)
	}
}

func (s *ServerSuite) dial(env *serverEnv) net.Conn {
	conn, err := net.Dial("unix", env.path)
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = conn.Close() })
	return conn
}

func (s *ServerSuite) write(conn net.Conn, line string) {
	_, err := conn.Write([]byte(line))
	s.Require().NoError(err)
}

func (s *ServerSuite) writeProbeAllow(conn net.Conn) {
	s.T().Helper()
	s.Require().NoError(conn.SetDeadline(time.Now().Add(waitFor)))
	s.write(conn, `{"t":"allow","host":"probe.example.com","port":443,"seq":1}`+"\n")
	raw, err := bufio.NewReader(conn).ReadBytes('\n')
	s.Require().NoError(err)
	s.Equal(encodeAck(1, true), raw)
}

func (s *ServerSuite) assertNoDecisionReply(conn net.Conn) {
	s.T().Helper()
	s.Require().NoError(conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond)))
	_, err := conn.Read(make([]byte, 1))
	s.Require().ErrorIs(err, os.ErrDeadlineExceeded)
}

func (s *ServerSuite) waitCounts(env *serverEnv, denials, allows int) {
	s.Eventually(func() bool {
		d, a := env.sink.counts()
		return d == denials && a == allows
	}, waitFor, waitTick)
}

type dispatchSink struct {
	server     *Server
	accepted   bool
	denials    []egress.Denial
	allows     []egress.Allow
	seenEvents []int
}

func (s *dispatchSink) Denied(d egress.Denial) {
	s.denials = append(s.denials, d)
	s.seenEvents = append(s.seenEvents, s.server.Stats().Events)
}

func (s *dispatchSink) Allowed(a egress.Allow) bool {
	s.allows = append(s.allows, a)
	s.seenEvents = append(s.seenEvents, s.server.Stats().Events)
	return s.accepted
}

func newDispatchServer(t *testing.T, accepted bool) (*Server, *dispatchSink) {
	t.Helper()
	sink := &dispatchSink{accepted: accepted}
	server, err := NewServer(sink, nil)
	require.NoError(t, err)
	sink.server = server
	return server, sink
}

func dispatchClosed(ch <-chan struct{}) bool {
	select {
	case <-ch:
		return true
	default:
		return false
	}
}

func TestServerDispatchInvalid(t *testing.T) {
	deny := `{"t":"deny","host":"a.example.com","port":443,"reason":"not_allowed"}` + "\n"
	cases := []struct {
		name  string
		raw   []byte
		ready bool
	}{
		{"garbage", []byte("garbage\n"), false},
		{"truncated", []byte(`{"t":"deny"`), false},
		{"unknown", []byte(`{"t":"unknown"}`), false},
		{"ack accepted unready", encodeAck(1, true), false},
		{"ack rejected unready", encodeAck(1, false), false},
		{"ack accepted ready", encodeAck(1, true), true},
		{"ack rejected ready", encodeAck(1, false), true},
		{"deny before ready", []byte(deny), false},
		{"allow before ready", []byte(testAllowLine), false},
		{"unhealthy", []byte(readyUnhealthy), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, sink := newDispatchServer(t, false)
			ready := tc.ready
			require.Nil(t, srv.dispatch(tc.raw, &ready))
			require.Equal(t, tc.ready, ready)
			require.Equal(t, ServerStats{Invalid: 1}, srv.Stats())
			require.Empty(t, sink.denials)
			require.Empty(t, sink.allows)
			require.Empty(t, sink.seenEvents)
			require.False(t, dispatchClosed(srv.Ready()))
			require.False(t, dispatchClosed(srv.Mismatch()))
		})
	}
}

func TestServerDispatchVersionLine(t *testing.T) {
	srv, sink := newDispatchServer(t, false)
	ready := false
	require.Nil(t, srv.dispatch([]byte(readyVersionLine), &ready))
	require.False(t, ready)
	require.Equal(t, ServerStats{}, srv.Stats())
	require.Empty(t, sink.denials)
	require.Empty(t, sink.allows)
	require.Empty(t, sink.seenEvents)
	require.False(t, dispatchClosed(srv.Ready()))
	require.False(t, dispatchClosed(srv.Mismatch()))
}

func TestServerDispatchMismatch(t *testing.T) {
	cases := []struct {
		name, raw string
		version   uint64
	}{
		{"missing", readyWithoutVersion, 0},
		{"version 1", readyV1, 1},
		{"version 3", readyWrongVersion, 3},
	}
	for _, tc := range cases {
		for _, initial := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s ready=%t", tc.name, initial), func(t *testing.T) {
				srv, sink := newDispatchServer(t, false)
				ready := initial
				require.Nil(t, srv.dispatch([]byte(tc.raw), &ready))
				require.Equal(t, initial, ready)
				require.Equal(t, ServerStats{Invalid: 1}, srv.Stats())
				require.Empty(t, sink.denials)
				require.Empty(t, sink.allows)
				require.Empty(t, sink.seenEvents)
				require.False(t, dispatchClosed(srv.Ready()))
				require.True(t, dispatchClosed(srv.Mismatch()))
				require.Equal(t, &MismatchError{Sidecar: tc.version}, srv.mismatchError())
			})
		}
	}
}

func TestServerDispatchReady(t *testing.T) {
	srv, sink := newDispatchServer(t, false)
	ready := false
	for range 2 {
		require.Nil(t, srv.dispatch(encodeReady(true), &ready))
		require.True(t, ready)
		require.True(t, dispatchClosed(srv.Ready()))
		require.False(t, dispatchClosed(srv.Mismatch()))
		require.Equal(t, ServerStats{}, srv.Stats())
		require.Empty(t, sink.denials)
		require.Empty(t, sink.allows)
		require.Empty(t, sink.seenEvents)
	}
}

func TestServerDispatchDecisions(t *testing.T) {
	deny := `{"t":"deny","host":"a.example.com","port":443,"reason":"not_allowed"}` + "\n"
	cases := []struct {
		name, raw string
		accepted  bool
		allow     bool
	}{
		{"deny", deny, false, false},
		{"allow accepted", testAllowLine, true, true},
		{"allow rejected", testAllowLine, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			srv, sink := newDispatchServer(t, tc.accepted)
			event, err := Decode([]byte(tc.raw))
			require.NoError(t, err)
			ready := true
			reply := srv.dispatch([]byte(tc.raw), &ready)
			if tc.allow {
				require.Equal(t, encodeAck(event.Seq, tc.accepted), reply)
				require.Equal(t, []egress.Allow{event.Allow}, sink.allows)
				require.Empty(t, sink.denials)
			} else {
				require.Nil(t, reply)
				require.Equal(t, []egress.Denial{event.Denial}, sink.denials)
				require.Empty(t, sink.allows)
			}
			require.True(t, ready)
			require.Equal(t, ServerStats{Events: 1}, srv.Stats())
			require.Equal(t, []int{0}, sink.seenEvents)
			require.False(t, dispatchClosed(srv.Ready()))
			require.False(t, dispatchClosed(srv.Mismatch()))
		})
	}
}

func TestServerDispatchSeparateReadyFlags(t *testing.T) {
	srv, sink := newDispatchServer(t, true)
	first, second := false, false
	require.Nil(t, srv.dispatch(encodeReady(true), &first))
	require.Nil(t, srv.dispatch([]byte(testAllowLine), &second))
	require.True(t, first)
	require.False(t, second)
	require.Equal(t, ServerStats{Invalid: 1}, srv.Stats())
	require.Empty(t, sink.denials)
	require.Empty(t, sink.allows)
	require.Empty(t, sink.seenEvents)
	require.True(t, dispatchClosed(srv.Ready()))
	require.False(t, dispatchClosed(srv.Mismatch()))
}
