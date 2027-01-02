package gateway

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"github.com/stretchr/testify/suite"
	"golang.org/x/crypto/ssh"
)

type ServerSuite struct {
	suite.Suite
}

func TestServerSuite(t *testing.T) {
	suite.Run(t, new(ServerSuite))
}

func (s *ServerSuite) TestAuthMatrixRefusesBeforeAnyBackendWork() {
	e := newGatewayEnv(s.T(), nil)
	good := e.grant(testUID1)
	stranger, _ := newTestKey(s.T())

	cases := map[string]func() error{
		"wrong key": func() error {
			_, err := e.dial(good.Grant.ID, stranger)

			return err
		},
		"unknown grant": func() error {
			_, err := e.dial("g-"+strings.Repeat("0", 32), good.Signer)

			return err
		},
		"account name as user": func() error {
			_, err := e.dial("dev", good.Signer)

			return err
		},
		"root as user": func() error {
			_, err := e.dial("root", good.Signer)

			return err
		},
	}
	for name, try := range cases {
		s.Require().Error(try(), name)
	}
	s.Zero(e.fc.opens.Load(), "no refused attempt may reach the backend")
}

func (s *ServerSuite) TestDisabledSwitchesRefuseBeforeBackend() {
	e := newGatewayEnv(s.T(), nil)
	g := e.grant(testUID1)

	e.mutate(func(p *Policy) { p.SetWorkspaceEnabled(testContext, testUID1, false) })
	_, err := e.dial(g.Grant.ID, g.Signer)
	s.Require().Error(err)

	e.mutate(func(p *Policy) { p.SetWorkspaceEnabled(testContext, testUID1, true) })
	e.mutate(func(p *Policy) { p.SetEnabled(false) })
	_, err = e.dial(g.Grant.ID, g.Signer)
	s.Require().Error(err)

	e.mutate(func(p *Policy) { p.SetEnabled(true) })
	e.mutate(func(p *Policy) { _, _ = p.RevokeGrant(g.Grant.ID) })
	_, err = e.dial(g.Grant.ID, g.Signer)
	s.Require().Error(err)
	s.Zero(e.fc.opens.Load())
}

func (s *ServerSuite) TestOnlyPublicKeyAuthIsOffered() {
	e := newGatewayEnv(s.T(), nil)
	g := e.grant(testUID1)
	stranger, _ := newTestKey(s.T())
	dialWith := func(auth ...ssh.AuthMethod) error {
		// A real grant ID: a refusal can only come from the method, not from an
		// unknown user.
		_, err := ssh.Dial("tcp", e.addr, &ssh.ClientConfig{
			User:            g.Grant.ID,
			Auth:            auth,
			HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // loopback test peer
		})

		return err
	}

	// The client lists a method in "attempted methods" only after the server
	// offered it, and none is always tried first.
	err := dialWith(ssh.Password("hunter2"))
	s.Require().Error(err)
	s.Contains(err.Error(), "attempted methods [none],", "the server must not offer password")
	err = dialWith()
	s.Require().Error(err, "the none method must never succeed")
	s.Contains(err.Error(), "attempted methods [none],")
	err = dialWith(
		ssh.Password("hunter2"),
		ssh.KeyboardInteractive(func(string, string, []string, []bool) ([]string, error) {
			return nil, nil
		}),
		ssh.PublicKeys(stranger),
	)
	s.Require().Error(err)
	s.Contains(err.Error(), "attempted methods [none publickey],",
		"only public-key authentication is offered")
	s.Zero(e.fc.opens.Load())
	s.Empty(e.srv.Connections())

	// The same grant ID and its own key still get in, so the refusals above
	// were about the method and the key, not the user.
	e.dialGrant(g)
}

func (s *ServerSuite) TestKeyCallbackStartsNoBackend() {
	e := newGatewayEnv(s.T(), nil)
	g := e.grant(testUID1)
	_, err := e.srv.authenticate(fakeMeta{user: g.Grant.ID}, g.Signer.PublicKey())
	s.Require().NoError(err)
	s.Zero(e.fc.opens.Load(), "a key query proves no possession and must not start a backend")
}

func (s *ServerSuite) TestBackendOpensOnceAfterAuth() {
	e := newGatewayEnv(s.T(), nil)
	g := e.grant(testUID1)
	c := e.dialGrant(g)
	out, err := c.NewSession()
	s.Require().NoError(err)
	s.Require().Error(out.Run("echo"), "exit status 3 is an error")
	s.Equal(int32(1), e.fc.opens.Load())
}

func (s *ServerSuite) TestExecStdoutStderrAndExitStatus() {
	e := newGatewayEnv(s.T(), nil)
	c := e.dialGrant(e.grant(testUID1))
	sess, err := c.NewSession()
	s.Require().NoError(err)
	var stdout, stderr bytes.Buffer
	sess.Stdout, sess.Stderr = &stdout, &stderr

	err = sess.Run("echo")
	var exit *ssh.ExitError
	s.Require().ErrorAs(err, &exit)
	s.Equal(3, exit.ExitStatus())
	s.Equal("out", stdout.String())
	s.Equal("err", stderr.String())
}

func (s *ServerSuite) TestBinaryStdinEOFAndHalfClose() {
	e := newGatewayEnv(s.T(), nil)
	c := e.dialGrant(e.grant(testUID1))
	sess, err := c.NewSession()
	s.Require().NoError(err)
	payload := make([]byte, 1<<20)
	_, err = rand.Read(payload)
	s.Require().NoError(err)
	for i := range 256 {
		payload[i] = byte(i)
	}
	var out bytes.Buffer
	sess.Stdin = bytes.NewReader(payload)
	sess.Stdout = &out

	s.Require().NoError(sess.Run("cat"))
	s.True(bytes.Equal(payload, out.Bytes()), "binary data must round trip unchanged")
}

func (s *ServerSuite) TestPtyWindowChangeAndSignal() {
	e := newGatewayEnv(s.T(), nil)
	c := e.dialGrant(e.grant(testUID1))
	sess, err := c.NewSession()
	s.Require().NoError(err)
	s.Require().NoError(sess.RequestPty("xterm-256color", 24, 80, ssh.TerminalModes{ssh.ECHO: 0}))
	in, err := sess.StdinPipe()
	s.Require().NoError(err)
	out, err := sess.StdoutPipe()
	s.Require().NoError(err)
	s.Require().NoError(sess.Shell())

	_, err = io.WriteString(in, "hello\n")
	s.Require().NoError(err)
	buf := make([]byte, 6)
	_, err = io.ReadFull(out, buf)
	s.Require().NoError(err)
	s.Equal("HELLO\n", string(buf))

	s.Require().NoError(sess.WindowChange(40, 120))
	s.Require().NoError(sess.Signal(ssh.SIGINT))
	eventually(s.T(), "backend saw window change", func() bool {
		e.fc.mu.Lock()
		defer e.fc.mu.Unlock()

		return len(e.fc.windows) == 2 && e.fc.windows[0] == 120 && e.fc.windows[1] == 40
	})
	eventually(s.T(), "backend saw signal", func() bool {
		return len(e.fc.list(&e.fc.signals)) == 1
	})
	s.Equal([]string{"xterm-256color"}, e.fc.list(&e.fc.terms))
	s.Require().NoError(in.Close())
	s.Require().NoError(sess.Wait())
}

func (s *ServerSuite) TestEnvFilter() {
	e := newGatewayEnv(s.T(), nil)
	c := e.dialGrant(e.grant(testUID1))
	sess, err := c.NewSession()
	s.Require().NoError(err)
	for _, name := range []string{"TERM", "LANG", "LC_ALL", "LC_MESSAGES"} {
		s.Require().NoError(sess.Setenv(name, "x"), name)
	}
	for _, name := range []string{"PATH", "LD_PRELOAD", "HOME", "SSH_AUTH_SOCK", "LCX", "LC_", "lc_all", "FOO"} {
		s.Require().Error(sess.Setenv(name, "x"), name)
	}
	s.Require().Error(sess.Setenv("LANG", strings.Repeat("x", maxEnvValue+1)))
	s.Require().Error(sess.Setenv("LANG", "a\x00b"))
	s.Equal([]string{"TERM", "LANG", "LC_ALL", "LC_MESSAGES"}, e.fc.list(&e.fc.envs))
}

func (s *ServerSuite) TestOneStartRequestPerSession() {
	e := newGatewayEnv(s.T(), nil)
	c := e.dialGrant(e.grant(testUID1))
	ch, reqs, err := c.OpenChannel("session", nil)
	s.Require().NoError(err)
	go ssh.DiscardRequests(reqs)

	ok, err := ch.SendRequest(reqExec, true, ssh.Marshal(stringPayload{Value: "sleep"}))
	s.Require().NoError(err)
	s.True(ok)
	for _, kind := range []string{reqExec, reqShell, reqSubsystem} {
		payload := ssh.Marshal(stringPayload{Value: testSFTP})
		if kind == reqShell {
			payload = nil
		}
		ok, err = ch.SendRequest(kind, true, payload)
		s.Require().NoError(err)
		s.False(ok, "second start request %s must be refused", kind)
	}
	_ = ch.Close()
}

func (s *ServerSuite) TestRefusedStartRequestKeepsTheSlot() {
	e := newGatewayEnv(s.T(), nil)
	c := e.dialGrant(e.grant(testUID1))
	ch, reqs, err := c.OpenChannel("session", nil)
	s.Require().NoError(err)
	go ssh.DiscardRequests(reqs)
	e.fc.refuseStart.Store(true)

	ok, err := ch.SendRequest(reqExec, true, ssh.Marshal(stringPayload{Value: testSleep}))
	s.Require().NoError(err)
	s.False(ok, "the backend refused this start")
	ok, err = ch.SendRequest(reqExec, true, ssh.Marshal(stringPayload{Value: testSleep}))
	s.Require().NoError(err)
	s.True(ok, "a refused start must not use up the session's single start")
	_ = ch.Close()
}

func (s *ServerSuite) TestKeepAliveDefaultsFillOnlyTheMissingSetting() {
	interval := newGatewayEnv(s.T(), func(o *ServerOptions) { o.KeepAliveInterval = time.Second })
	s.Equal(time.Second, interval.srv.keepAlive, "an explicit interval is kept")
	s.Positive(interval.srv.keepAliveMax, "the missing count gets its default")

	count := newGatewayEnv(s.T(), func(o *ServerOptions) { o.KeepAliveMax = 7 })
	s.Equal(7, count.srv.keepAliveMax, "an explicit count is kept")
	s.Positive(count.srv.keepAlive, "the missing interval gets its default")
}

func (s *ServerSuite) TestSignalAskingForReplyIsRefusedNotForwarded() {
	e := newGatewayEnv(s.T(), nil)
	c := e.dialGrant(e.grant(testUID1))
	ch, reqs, err := c.OpenChannel("session", nil)
	s.Require().NoError(err)
	go ssh.DiscardRequests(reqs)
	ok, err := ch.SendRequest(reqExec, true, ssh.Marshal(stringPayload{Value: testSleep}))
	s.Require().NoError(err)
	s.Require().True(ok)

	answered := make(chan bool, 1)
	go func() {
		ok, _ := ch.SendRequest(reqSignal, true, ssh.Marshal(stringPayload{Value: "HUP"}))
		answered <- ok
	}()
	select {
	case ok := <-answered:
		s.False(ok, "a reply-requesting signal is refused")
	case <-time.After(3 * time.Second):
		s.Fail("the signal request was forwarded and never answered")
	}
	s.Require().NoError(ch.Close())
}

func (s *ServerSuite) TestRejectedRequestsAndChannels() {
	e := newGatewayEnv(s.T(), nil)
	c := e.dialGrant(e.grant(testUID1))
	ch, reqs, err := c.OpenChannel("session", nil)
	s.Require().NoError(err)
	go ssh.DiscardRequests(reqs)
	for _, kind := range []string{
		"x11-req", "auth-agent-req@openssh.com", "eow@openssh.com", "unknown-request",
		"break", "xon-xoff",
	} {
		ok, err := ch.SendRequest(kind, true, nil)
		s.Require().NoError(err, kind)
		s.False(ok, kind)
	}
	ok, err := ch.SendRequest(reqSubsystem, true, ssh.Marshal(stringPayload{Value: "netconf"}))
	s.Require().NoError(err)
	s.False(ok)
	ok, err = ch.SendRequest(reqSignal, true, ssh.Marshal(stringPayload{Value: "USR3"}))
	s.Require().NoError(err)
	s.False(ok)
	ok, err = ch.SendRequest(
		reqPty,
		true,
		ssh.Marshal(ptyPayload{Term: "../etc", Columns: 80, Rows: 24}),
	)
	s.Require().NoError(err)
	s.False(ok)
	_ = ch.Close()

	for _, kind := range []string{
		"x11", "tun@openssh.com", "direct-streamlocal@openssh.com", "forwarded-tcpip", "bogus",
	} {
		_, _, err := c.OpenChannel(kind, nil)
		var oce *ssh.OpenChannelError
		s.Require().ErrorAs(err, &oce, kind)
	}
	for _, kind := range []string{"tcpip-forward", "cancel-tcpip-forward", "streamlocal-forward@openssh.com", "bogus"} {
		ok, _, err := c.SendRequest(kind, true, nil)
		s.Require().NoError(err, kind)
		s.False(ok, kind)
	}
	ok, _, err = c.SendRequest("keepalive@openssh.com", true, nil)
	s.Require().NoError(err)
	s.True(ok, "keepalive is answered locally")
}

func (s *ServerSuite) TestSFTPBinaryTransfer() {
	e := newGatewayEnv(s.T(), nil)
	c := e.dialGrant(e.grant(testUID1))
	client, err := sftp.NewClient(c)
	s.Require().NoError(err)
	defer func() { _ = client.Close() }()

	data := make([]byte, 300<<10)
	_, err = rand.Read(data)
	s.Require().NoError(err)
	path := filepath.Join(s.T().TempDir(), "blob.bin")
	f, err := client.Create(path)
	s.Require().NoError(err)
	_, err = f.Write(data)
	s.Require().NoError(err)
	s.Require().NoError(f.Close())

	got, err := os.ReadFile(path) //nolint:gosec // test temp dir
	s.Require().NoError(err)
	s.True(bytes.Equal(data, got))
	rf, err := client.Open(path)
	s.Require().NoError(err)
	back, err := io.ReadAll(rf)
	s.Require().NoError(err)
	s.Require().NoError(rf.Close(), "the read handle must close cleanly")
	s.True(bytes.Equal(data, back))
}

// startService returns a TCP listener and a channel that reports accepts.
func startService(t testing.TB, banner string) (string, chan struct{}) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	accepted := make(chan struct{}, 8)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			accepted <- struct{}{}
			go func() {
				defer func() { _ = conn.Close() }()
				_, _ = io.WriteString(conn, banner)
			}()
		}
	}()

	return ln.Addr().String(), accepted
}

func (s *ServerSuite) TestDirectTCPIPOnlyReachesContainerLoopback() {
	e := newGatewayEnv(s.T(), nil)
	containerAddr, _ := startService(s.T(), "container")
	hostAddr, hostAccepted := startService(s.T(), "host")
	e.fc.loopbackAddr = containerAddr
	c := e.dialGrant(e.grant(testUID1))
	_, hostPort, _ := net.SplitHostPort(hostAddr)

	for _, host := range []string{loopbackV4, "localhost", "LOCALHOST", "::1"} {
		conn, err := c.Dial("tcp", net.JoinHostPort(host, hostPort))
		s.Require().NoError(err, host)
		banner, err := io.ReadAll(conn)
		s.Require().NoError(err)
		s.Equal("container", string(banner), "the dial must run inside the container")
		_ = conn.Close()
	}
	s.Equal([]string{loopbackV4, loopbackV4, loopbackV4, "::1"}, e.fc.list(&e.fc.dials))
	select {
	case <-hostAccepted:
		s.Fail("the gateway host service must never be dialed")
	default:
	}

	denied := []string{
		"example.com:80", "10.0.0.5:22", "0.0.0.0:80", "169.254.169.254:80", "[::]:80",
		"127.0.0.2:80", "[::ffff:127.0.0.1]:80", "localhost.example.com:80", "127.0.0.1.:80",
	}
	for _, target := range denied {
		_, err := c.Dial("tcp", target)
		s.Require().Error(err, target)
	}
	s.Len(e.fc.list(&e.fc.dials), 4, "denied targets must not reach the backend")
}

func (s *ServerSuite) TestDirectTCPIPPayloadValidation() {
	good := ssh.Marshal(
		tcpipPayload{Host: loopbackV4, Port: 8080, OrigHost: "10.0.0.2", OrigPort: 5555},
	)
	_, err := parseDirectTCPIP(good)
	s.Require().NoError(err)

	bad := map[string][]byte{
		"port zero":    ssh.Marshal(tcpipPayload{Host: loopbackV4, Port: 0}),
		"port too big": ssh.Marshal(tcpipPayload{Host: loopbackV4, Port: 70000}),
		"origin port":  ssh.Marshal(tcpipPayload{Host: loopbackV4, Port: 1, OrigPort: 70000}),
		"origin ctl":   ssh.Marshal(tcpipPayload{Host: loopbackV4, Port: 1, OrigHost: "a\nb"}),
		"origin long": ssh.Marshal(
			tcpipPayload{Host: loopbackV4, Port: 1, OrigHost: strings.Repeat("a", 300)},
		),
		"oversize":      append(append([]byte{}, good...), make([]byte, maxTCPIPPayload)...),
		"truncated":     good[:6],
		"empty":         nil,
		"long host":     ssh.Marshal(tcpipPayload{Host: strings.Repeat("a", 900), Port: 1}),
		"bogus length":  {0xff, 0xff, 0xff, 0xff, 'a'},
		"remote target": ssh.Marshal(tcpipPayload{Host: "8.8.8.8", Port: 53}),
	}
	for name, payload := range bad {
		_, err := parseDirectTCPIP(payload)
		s.Error(err, name)
	}
}

func (s *ServerSuite) TestRevokeClosesLiveSessionsAndBackend() {
	e := newGatewayEnv(s.T(), nil)
	a, b := e.grant(testUID1), e.grant(testUID2)
	ca, cb := e.dialGrant(a), e.dialGrant(b)
	sa, err := ca.NewSession()
	s.Require().NoError(err)
	_, err = sa.StdinPipe()
	s.Require().NoError(err)
	s.Require().NoError(sa.Start("sleep"))
	eventually(s.T(), "both backends open", func() bool { return e.fc.opens.Load() == 2 })

	gen := e.mutate(func(p *Policy) { _, _ = p.RevokeGrant(a.Grant.ID) })

	s.Equal(e.policy.Gateway.Generation, gen)
	s.Require().Error(sa.Wait(), "the revoked session must end")
	eventually(s.T(), "revoked connection closed", func() bool { return e.fc.closes.Load() == 1 })
	_, err = e.dial(a.Grant.ID, a.Signer)
	s.Require().Error(err, "new attempts with a revoked grant fail")

	sb, err := cb.NewSession()
	s.Require().NoError(err)
	s.Require().Error(sb.Run("echo"), "other grants keep working (exit status 3)")
	s.Len(e.srv.Connections(), 1)
}

func (s *ServerSuite) TestRevokeDoesNotWaitForSlowBackendClose() {
	e := newGatewayEnv(s.T(), nil)
	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseHook := func() { releaseOnce.Do(func() { close(release) }) }
	// A failed assertion must not leave the hook blocked: server cleanup
	// would wait for it and the test would hang instead of failing.
	s.T().Cleanup(releaseHook)
	e.fc.setCloseHook(func() { <-release })
	a, b := e.grant(testUID1), e.grant(testUID2)
	ca := e.dialGrant(a)
	e.dialGrant(b)
	// opens counts Open calls, not adopted backends. Revoke must meet two
	// connected backends so the close runs through the background teardown.
	eventually(s.T(), "both backends connected", func() bool { return connectedCount(e.srv) == 2 })

	done := make(chan struct{})
	go func() {
		defer close(done)
		e.mutate(func(p *Policy) {
			_, _ = p.RevokeGrant(a.Grant.ID)
			_, _ = p.RevokeGrant(b.Grant.ID)
		})
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		s.T().Fatal("ApplyPolicy waited for the backend close")
	}
	eventually(s.T(), "guest transport closed", func() bool {
		_, _, err := ca.SendRequest(keepAliveRequest, true, nil)

		return err != nil
	})
	s.Zero(e.fc.closes.Load(), "the backend close is still blocked")

	releaseHook()
	eventually(s.T(), "backends closed", func() bool { return e.fc.closes.Load() == 2 })
}

func (s *ServerSuite) TestDisableWorkspaceAndGatewayCloseConnections() {
	e := newGatewayEnv(s.T(), nil)
	a, b := e.grant(testUID1), e.grant(testUID2)
	ca, cb := e.dialGrant(a), e.dialGrant(b)

	e.mutate(func(p *Policy) { p.SetWorkspaceEnabled(testContext, testUID1, false) })
	eventually(s.T(), "workspace connection closed", func() bool {
		_, _, err := ca.SendRequest("keepalive@openssh.com", true, nil)

		return err != nil
	})
	e.mutate(func(p *Policy) { p.SetEnabled(false) })
	eventually(s.T(), "all connections closed", func() bool {
		_, _, err := cb.SendRequest("keepalive@openssh.com", true, nil)

		return err != nil
	})
}

func (s *ServerSuite) TestNewChannelAfterRevokeIsNeverAccepted() {
	e := newGatewayEnv(s.T(), nil)
	g := e.grant(testUID1)
	c := e.dialGrant(g)
	sess, err := c.NewSession()
	s.Require().NoError(err)
	s.Require().Error(sess.Run("echo"))

	// Stale policy pointer is replaced without closing: simulates a revoke that
	// races a channel open. The channel check alone must refuse it.
	revoked := e.policy.Clone()
	_, _ = revoked.RevokeGrant(g.Grant.ID)
	e.srv.policy.Store(revoked)
	_, _, err = c.OpenChannel("session", nil)
	s.Require().Error(err)
}

func (s *ServerSuite) TestRevokeDuringBackendStartup() {
	e := newGatewayEnv(s.T(), nil)
	started := make(chan struct{})
	e.fc.setOpenHook(func(ctx context.Context, _ Decision) error {
		close(started)
		<-ctx.Done()

		return ctx.Err()
	})
	g := e.grant(testUID1)
	c := e.dialGrant(g)
	<-started
	opened := make(chan error, 1)
	go func() {
		_, _, err := c.OpenChannel("session", nil)
		opened <- err
	}()

	e.mutate(func(p *Policy) { _, _ = p.RevokeGrant(g.Grant.ID) })
	select {
	case err := <-opened:
		s.Require().Error(err, "a channel opened during startup must not be accepted")
	case <-time.After(5 * time.Second):
		s.Fail("pending channel open was not released by the revoke")
	}
	eventually(s.T(), "connection closed", func() bool { return len(e.srv.Connections()) == 0 })
	s.Zero(e.fc.closes.Load(), "no backend was ever created")
}

func (s *ServerSuite) TestGuestErrorGivesAReadableRefusal() {
	const msg = "the agent is too old"
	e := newGatewayEnv(s.T(), nil)
	e.fc.setOpenHook(func(context.Context, Decision) error {
		return &GuestError{Message: msg, Err: errTestBackend}
	})
	c := e.dialGrant(e.grant(testUID1))

	for range 2 {
		sess, err := c.NewSession()
		s.Require().NoError(err)
		var stderr bytes.Buffer
		sess.Stderr = &stderr
		var exit *ssh.ExitError
		s.Require().ErrorAs(sess.Run("echo"), &exit)
		s.Equal(1, exit.ExitStatus())
		s.Contains(stderr.String(), msg)
	}
	_, err := c.Dial("tcp", "127.0.0.1:80")
	s.Require().Error(err)
	s.Contains(err.Error(), msg)
	s.Equal(int32(1), e.fc.opens.Load(), "no retry and no fallback backend")
	s.Zero(e.fc.closes.Load())
}

func (s *ServerSuite) TestBackendFailureClosesOnlyThatConnection() {
	e := newGatewayEnv(s.T(), nil)
	// Set before the grants are published, so no connection can read it early.
	e.fc.setOpenHook(func(_ context.Context, d Decision) error {
		if d.Grant.WorkspaceUID == "uid-bad" {
			return errTestBackend
		}

		return nil
	})
	bad, good := e.grant("uid-bad"), e.grant("uid-good")
	cBad, cGood := e.dialGrant(bad), e.dialGrant(good)
	eventually(s.T(), "failed connection closed", func() bool {
		_, _, err := cBad.SendRequest("keepalive@openssh.com", true, nil)

		return err != nil
	})
	sess, err := cGood.NewSession()
	s.Require().NoError(err)
	s.Require().Error(sess.Run("echo"), "healthy connection still serves (exit status 3)")
}

func (s *ServerSuite) TestDisconnectAndSessions() {
	e := newGatewayEnv(s.T(), nil)
	g := e.grant(testUID1)
	c := e.dialGrant(g)
	eventually(s.T(), "listed as connected", func() bool {
		list := e.srv.Connections()

		return len(list) == 1 && list[0].Phase == "connected"
	})
	info := e.srv.Connections()[0]
	s.Equal(g.Grant.ID, info.GrantID)
	s.Equal(testUID1, info.WorkspaceUID)
	s.Equal(g.Grant.Fingerprint, info.Fingerprint)
	s.True(strings.HasPrefix(info.ID, "c-"))

	s.False(e.srv.Disconnect("c-unknown"))
	s.True(e.srv.Disconnect(info.ID))
	eventually(s.T(), "client sees the close", func() bool {
		_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)

		return err != nil
	})
	eventually(s.T(), "connection removed", func() bool { return len(e.srv.Connections()) == 0 })
	s.Equal(int32(1), e.fc.closes.Load())
}

// admissionEnv uses small limits. The pre-auth deadline stays generous unless
// a test is about the deadline, so a loaded machine cannot fail a handshake.
func admissionEnv(t testing.TB, deadline time.Duration) *gatewayEnv {
	return newGatewayEnv(t, func(o *ServerOptions) {
		o.Limits = Limits{
			MaxHandshakes: 2, MaxConnections: 2, MaxChannels: 2, PreAuthDeadline: deadline,
		}
	})
}

const (
	shortDeadline = 300 * time.Millisecond
	longDeadline  = 30 * time.Second
)

// closedByServer reports whether the server ends a raw socket within d.
func closedByServer(c net.Conn, d time.Duration) error {
	_ = c.SetReadDeadline(time.Now().Add(d))
	_, err := io.ReadAll(c)

	return err
}

func (s *ServerSuite) TestPreAuthDeadlineClosesSilentPeer() {
	e := admissionEnv(s.T(), shortDeadline)
	silent, err := net.Dial("tcp", e.addr)
	s.Require().NoError(err)
	defer func() { _ = silent.Close() }()
	s.Require().NoError(closedByServer(silent, 3*time.Second))
}

func (s *ServerSuite) TestHandshakeLimit() {
	e := admissionEnv(s.T(), longDeadline)
	var stalled []net.Conn
	for range 2 {
		c, err := net.Dial("tcp", e.addr)
		s.Require().NoError(err)
		stalled = append(stalled, c)
	}
	defer func() {
		for _, c := range stalled {
			_ = c.Close()
		}
	}()
	eventually(
		s.T(),
		"both handshake slots taken",
		func() bool { return len(e.srv.handshakes) == 2 },
	)
	extra, err := net.Dial("tcp", e.addr)
	s.Require().NoError(err)
	defer func() { _ = extra.Close() }()
	s.Require().NoError(closedByServer(extra, 200*time.Millisecond+time.Second),
		"a handshake over the limit is closed at once")
}

// connectedCount counts connections whose backend is adopted, as opposed to
// merely listed.
func connectedCount(srv *Server) int {
	n := 0
	for _, info := range srv.Connections() {
		if info.Phase == "connected" {
			n++
		}
	}

	return n
}

func (s *ServerSuite) TestConnectionLimit() {
	e := admissionEnv(s.T(), longDeadline)
	g := e.grant(testUID1)
	c1, c2 := e.dialGrant(g), e.dialGrant(g)
	eventually(s.T(), "both backends connected", func() bool { return connectedCount(e.srv) == 2 })

	// The handshake finishes before the limit applies, so the third dial
	// succeeds and the server then drops it. A dial error would be an auth or
	// transport fault, not the limit.
	c3, err := e.dial(g.Grant.ID, g.Signer)
	s.Require().NoError(err, "the third connection authenticates; only the limit refuses it")
	defer func() { _ = c3.Close() }()
	eventually(s.T(), "third connection dropped", func() bool { return connClosed(c3) })
	s.Len(e.srv.Connections(), 2, "the refused connection holds no slot")
	s.False(connClosed(c1), "an admitted connection is not the one dropped")
	s.False(connClosed(c2), "an admitted connection is not the one dropped")
	s.Equal(int32(2), e.fc.opens.Load(), "the refused connection never started a backend")

	// The same key and grant are admitted once a slot frees, so the refusal
	// above was the limit and not the credentials.
	s.Require().NoError(c1.Close())
	eventually(s.T(), "a slot freed", func() bool { return len(e.srv.Connections()) == 1 })
	again := e.dialGrant(g)
	eventually(s.T(), "the freed slot is reused", func() bool {
		return connectedCount(e.srv) == 2 && !connClosed(again)
	})
}

func (s *ServerSuite) TestChannelLimit() {
	e := admissionEnv(s.T(), longDeadline)
	c := e.dialGrant(e.grant(testUID1))
	var chans []ssh.Channel
	for range 2 {
		ch, reqs, err := c.OpenChannel("session", nil)
		s.Require().NoError(err)
		go ssh.DiscardRequests(reqs)
		chans = append(chans, ch)
	}
	_, _, err := c.OpenChannel("session", nil)
	oce, ok := errors.AsType[*ssh.OpenChannelError](err)
	s.Require().True(ok)
	s.Equal(ssh.ResourceShortage, oce.Reason)
	for _, ch := range chans {
		_ = ch.Close()
	}
}

func (s *ServerSuite) TestKeepAliveClosesUnresponsiveClient() {
	e := newGatewayEnv(s.T(), func(o *ServerOptions) {
		o.KeepAliveInterval = 100 * time.Millisecond
		o.KeepAliveMax = 2
		o.KeepAliveProbe = 120 * time.Millisecond
	})
	g := e.grant(testUID1)
	raw, err := net.Dial("tcp", e.addr)
	s.Require().NoError(err)
	defer func() { _ = raw.Close() }()
	conn, _, reqs, err := ssh.NewClientConn(raw, e.addr, &ssh.ClientConfig{
		User:            g.Grant.ID,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(g.Signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // loopback test peer
	})
	s.Require().NoError(err)
	defer func() { _ = conn.Close() }()
	// A probe on the wire proves the server admitted and registered the
	// connection. Without it an empty connection list proves nothing.
	select {
	case req := <-reqs:
		s.Require().NotNil(req, "the connection closed before any keepalive probe arrived")
		s.Require().Equal("keepalive@openssh.com", req.Type)
	case <-time.After(5 * time.Second):
		s.FailNow("the connection was never admitted: no keepalive probe arrived")
	}
	s.Len(e.srv.Connections(), 1, "the connection is live before the teardown")
	// The probe is never answered, nor are the ones after it.
	eventually(s.T(), "unresponsive client closed", func() bool {
		return len(e.srv.Connections()) == 0
	})
}

func (s *ServerSuite) TestServerCloseStopsEverything() {
	e := newGatewayEnv(s.T(), nil)
	c := e.dialGrant(e.grant(testUID1))
	eventually(s.T(), "backend connected", func() bool {
		list := e.srv.Connections()

		return len(list) == 1 && list[0].Phase == "connected"
	})
	s.Require().NoError(e.srv.Close())
	eventually(s.T(), "client closed", func() bool {
		_, _, err := c.SendRequest("keepalive@openssh.com", true, nil)

		return err != nil
	})
	s.Equal(int32(1), e.fc.closes.Load())
	_, err := e.dial("x", nil)
	s.Require().Error(err)
	s.Error(e.srv.Serve(nopListener{}))
}

func (s *ServerSuite) TestBackendConnCloseIsIdempotent() {
	var n int
	bc := NewBackendConn(nil, func() error { n++; return errors.New("once") })
	s.Require().Error(bc.Close())
	s.Require().Error(bc.Close())
	s.Equal(1, n)
}

type fakeMeta struct {
	ssh.ConnMetadata
	user string
}

func (m fakeMeta) User() string         { return m.user }
func (m fakeMeta) RemoteAddr() net.Addr { return &net.TCPAddr{} }

type nopListener struct{ net.Listener }

func (nopListener) Close() error { return nil }

// gateListener hands out one socket, but only once the test releases Accept.
// It models a socket that was accepted just before Close ran.
type gateListener struct {
	net.Listener
	conn    net.Conn
	entered chan struct{}
	release chan struct{}
	done    chan struct{}
	once    sync.Once
	served  atomic.Bool
}

func newGateListener(conn net.Conn) *gateListener {
	return &gateListener{
		conn: conn, entered: make(chan struct{}), release: make(chan struct{}),
		done: make(chan struct{}),
	}
}

func (l *gateListener) Accept() (net.Conn, error) {
	if l.served.CompareAndSwap(false, true) {
		close(l.entered)
		<-l.release

		return l.conn, nil
	}
	<-l.done

	return nil, net.ErrClosed
}

func (l *gateListener) Close() error {
	l.once.Do(func() { close(l.done) })

	return nil
}

func (s *ServerSuite) TestSocketAcceptedAfterCloseIsRefusedNotServed() {
	e := newGatewayEnv(s.T(), nil)
	peer, accepted := net.Pipe()
	defer func() { _ = peer.Close() }()
	ln := newGateListener(accepted)
	served := make(chan error, 1)
	go func() { served <- e.srv.Serve(ln) }()
	<-ln.entered

	s.Require().NoError(e.srv.Close())
	close(ln.release)
	select {
	case err := <-served:
		s.Require().NoError(err)
	case <-time.After(5 * time.Second):
		s.FailNow("Serve did not return")
	}

	// A served socket would start the SSH handshake and send its banner.
	_ = peer.SetReadDeadline(time.Now().Add(5 * time.Second))
	n, err := peer.Read(make([]byte, 1))
	s.Zero(n, "no handler may run for a socket accepted after Close")
	s.Require().ErrorIs(err, io.EOF)
}

func (s *ServerSuite) TestCloseDoesNotWaitForTheHandshakeDeadline() {
	e := newGatewayEnv(s.T(), func(o *ServerOptions) {
		o.Limits.PreAuthDeadline = time.Minute
	})
	raw, err := net.Dial("tcp", e.addr)
	s.Require().NoError(err)
	defer func() { _ = raw.Close() }()
	// The banner shows the server is inside the handshake, waiting for us.
	_ = raw.SetReadDeadline(time.Now().Add(5 * time.Second))
	banner := make([]byte, len(serverBanner))
	_, err = io.ReadFull(raw, banner)
	s.Require().NoError(err)

	closed := make(chan struct{})
	go func() {
		_ = e.srv.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(10 * time.Second):
		s.Fail("Close waited for a stalled handshake")
	}
}

// gatedConn blocks Close once armed, so a test can hold one caller of
// connection.close between marking the connection closed and dropping the
// transport.
type gatedConn struct {
	net.Conn
	armed   atomic.Bool
	entered chan struct{}
	gate    chan struct{}
	once    sync.Once
}

func (g *gatedConn) Close() error {
	if g.armed.Load() {
		g.once.Do(func() { close(g.entered) })
		<-g.gate
	}

	return g.Conn.Close()
}

type gatedListener struct {
	net.Listener
	conns chan *gatedConn
}

func (l *gatedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	g := &gatedConn{Conn: c, entered: make(chan struct{}), gate: make(chan struct{})}
	l.conns <- g

	return g, nil
}

func (s *ServerSuite) TestRepeatCloseWaitsUntilTheTransportIsDown() {
	e := newGatewayEnv(s.T(), nil)
	inner, err := net.Listen("tcp", "127.0.0.1:0")
	s.Require().NoError(err)
	ln := &gatedListener{Listener: inner, conns: make(chan *gatedConn, 1)}
	go func() { _ = e.srv.Serve(ln) }()
	g := e.grant(testUID1)
	client, err := ssh.Dial("tcp", inner.Addr().String(), &ssh.ClientConfig{
		User:            g.Grant.ID,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(g.Signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // loopback test peer
		Timeout:         5 * time.Second,
	})
	s.Require().NoError(err)
	defer func() { _ = client.Close() }()
	gated := <-ln.conns
	eventually(s.T(), "connection registered", func() bool { return len(e.srv.snapshot()) == 1 })
	c := e.srv.snapshot()[0]

	gated.armed.Store(true)
	first := make(chan struct{})
	go func() {
		c.close("first")
		close(first)
	}()
	<-gated.entered
	second := make(chan struct{})
	go func() {
		c.close("second")
		close(second)
	}()
	select {
	case <-second:
		s.Fail("a repeat close returned while the transport was still up")
	case <-time.After(200 * time.Millisecond):
	}

	close(gated.gate)
	for _, done := range []chan struct{}{first, second} {
		select {
		case <-done:
		case <-time.After(5 * time.Second):
			s.FailNow("close did not finish after the transport closed")
		}
	}
}

func (s *ServerSuite) TestKeepAliveDoesNotQueueProbesBehindAnUnansweredOne() {
	const interval = 300 * time.Millisecond
	e := newGatewayEnv(s.T(), func(o *ServerOptions) {
		o.KeepAliveInterval = interval
		o.KeepAliveMax = 100
		o.KeepAliveProbe = 50 * time.Millisecond
	})
	g := e.grant(testUID1)
	raw, err := net.Dial("tcp", e.addr)
	s.Require().NoError(err)
	defer func() { _ = raw.Close() }()
	conn, _, reqs, err := ssh.NewClientConn(raw, e.addr, &ssh.ClientConfig{
		User:            g.Grant.ID,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(g.Signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // loopback test peer
	})
	s.Require().NoError(err)
	defer func() { _ = conn.Close() }()

	var first *ssh.Request
	select {
	case first = <-reqs:
	case <-time.After(5 * time.Second):
		s.FailNow("no keepalive probe arrived")
	}
	// Hold the reply across three more ticks. A probe queued behind it would
	// go out the moment the reply is sent.
	time.Sleep(interval*3 + interval/3)
	s.Require().NoError(first.Reply(true, nil))
	select {
	case <-reqs:
		s.Fail("a second probe was queued behind the unanswered one")
	case <-time.After(interval / 3):
	}
	select {
	case next := <-reqs:
		s.Require().NoError(next.Reply(true, nil))
	case <-time.After(5 * time.Second):
		s.Fail("probing did not resume on the next tick")
	}
	s.Len(e.srv.Connections(), 1, "a slow reply must not drop a healthy connection")
}

func (s *ServerSuite) TestRefusedSessionAcknowledgesOnlyApprovedRequests() {
	const msg = "the agent is too old"
	e := newGatewayEnv(s.T(), nil)
	e.fc.setOpenHook(func(context.Context, Decision) error {
		return &GuestError{Message: msg, Err: errTestBackend}
	})
	c := e.dialGrant(e.grant(testUID1))
	ch, reqs, err := c.OpenChannel("session", nil)
	s.Require().NoError(err)
	go ssh.DiscardRequests(reqs)
	pty := ssh.Marshal(ptyPayload{Term: "vt100", Columns: 80, Rows: 24})
	env := func(name string) []byte { return ssh.Marshal(envPayload{Name: name, Value: "x"}) }

	cases := []struct {
		kind    string
		payload []byte
		want    bool
	}{
		{reqPty, pty, true},
		{reqEnv, env("TERM"), true},
		{reqEnv, env("AWS_SECRET_ACCESS_KEY"), false},
		{"bogus-request", nil, false},
		{"other-request@example.com", nil, false},
		{reqSubsystem, ssh.Marshal(stringPayload{"netconf"}), false},
	}
	for _, tc := range cases {
		ok, err := ch.SendRequest(tc.kind, true, tc.payload)
		s.Require().NoError(err, tc.kind)
		s.Equal(tc.want, ok, tc.kind)
	}
	ok, err := ch.SendRequest(reqExec, true, ssh.Marshal(stringPayload{"echo"}))
	s.Require().NoError(err)
	s.True(ok, "the start request is acknowledged before the refusal is shown")
	stderr, err := io.ReadAll(ch.Stderr())
	s.Require().NoError(err)
	s.Contains(string(stderr), msg)
}

func (s *ServerSuite) TestExitStatusReachesGuestBeforeEOF() {
	e := newGatewayEnv(s.T(), nil)
	client := e.dialGrant(e.grant(testUID1))

	for range 50 {
		ch, reqs, err := client.OpenChannel(channelSession, nil)
		s.Require().NoError(err)
		ok, err := ch.SendRequest(reqExec, true, ssh.Marshal(stringPayload{Value: "echo"}))
		s.Require().NoError(err)
		s.Require().True(ok)

		_, err = io.ReadAll(ch)
		s.Require().NoError(err)

		select {
		case r := <-reqs:
			s.Require().NotNil(r)
			s.Require().Equal("exit-status", r.Type)
		default:
			s.Require().Fail("EOF arrived before the exit status")
		}
		_ = ch.Close()
	}
}
