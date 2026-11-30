//go:build !windows

package sidecar

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/egress"
	"github.com/devsy-org/devsy/pkg/pool/egress/channel"
	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
)

func (s *RunSuite) TestRunReportsRefusedCONNECTsToTheSessionSocket() {
	p := s.startPool()
	cfg := s.config(p.path)
	loopback, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	s.Require().NoError(err)
	defer func() { _ = loopback.Close() }()
	port := loopback.Addr().(*net.TCPAddr).Port
	cfg.Egress.Allow = []poolconfig.AllowRule{{CIDR: "127.0.0.1/32", Ports: []int{port}}}

	var recorder egress.Recorder
	run := s.startSidecar(cfg, Options{WrapRecorder: func(r egress.Recorder) egress.Recorder {
		recorder = r
		return r
	}})
	addr := s.proxyAddr(run)
	s.waitReady(p)
	sender, ok := recorder.(*channel.Sender)
	s.Require().True(ok, "expected the sidecar's event sender")
	// The pool can read the ready line before the sender marks itself healthy.
	s.Require().Eventually(sender.Healthy, waitFor, waitTick, "sender never became healthy")

	s.assertRefusedConnect(addr, loopback.Addr().String(), cfg.SessionID)
	const unlisted = "unlisted.example.com"
	s.assertRefusedConnect(addr, net.JoinHostPort(unlisted, strconv.Itoa(port)), cfg.SessionID)

	run.cancel()
	s.waitForExit(run.done)
	p.cancel()
	s.waitForExit(p.done)

	s.Equal(2, p.server.Stats().Events)
	s.Equal([]egress.Denial{
		{Target: egress.Target{Host: "127.0.0.1", Port: port}, Reason: "ip_literal"},
		{Target: egress.Target{Host: unlisted, Port: port}, Reason: "not_allowed"},
	}, p.sink.denied())
	s.Require().NoError(loopback.SetDeadline(time.Now().Add(100 * time.Millisecond)))
	conn, err := loopback.AcceptTCP()
	if conn != nil {
		_ = conn.Close()
	}
	s.ErrorIs(err, os.ErrDeadlineExceeded, "a denied request reached the loopback listener")
}

func (s *RunSuite) assertRefusedConnect(addr, target, session string) {
	s.T().Helper()
	conn, err := net.DialTimeout("tcp", addr, waitFor)
	s.Require().NoError(err)
	defer func() { _ = conn.Close() }()
	s.Require().NoError(conn.SetDeadline(time.Now().Add(waitFor)))
	_, err = fmt.Fprintf(conn, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", target, target)
	s.Require().NoError(err)
	resp, err := http.ReadResponse(bufio.NewReader(conn), &http.Request{Method: http.MethodConnect})
	s.Require().NoError(err)
	defer func() { _ = resp.Body.Close() }()
	s.Require().Equal(http.StatusForbidden, resp.StatusCode)
	body, err := io.ReadAll(resp.Body)
	s.Require().NoError(err)
	s.Equal("egress denied for session "+session+"\n", string(body))
}

func (s *RunSuite) waitForExit(done chan error) {
	s.T().Helper()
	select {
	case err := <-done:
		done <- err // Leave the result for the start helper's cleanup.
		s.Require().NoError(err)
	case <-time.After(waitFor):
		s.FailNow("Run did not exit")
	}
}
