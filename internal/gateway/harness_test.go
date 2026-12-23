package gateway

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/pkg/sftp"
	"golang.org/x/crypto/ssh"
)

// fakeContainer plays the final per-user SSH server of a workspace. Each Open
// returns a client wired to a fresh in-memory server, like the real connector.
type fakeContainer struct {
	t       testing.TB
	hostKey ssh.Signer

	opens  atomic.Int32
	closes atomic.Int32

	// openHook runs inside Open. A non-nil error fails the backend. Guarded
	// by mu: use setOpenHook.
	openHook func(ctx context.Context, d Decision) error

	// refuseStart makes the next shell, exec or subsystem request fail once.
	refuseStart atomic.Bool

	// closeHook runs inside the backend close function, before it is counted.
	// Guarded by mu: use setCloseHook.
	closeHook func()

	// loopbackAddr is the service the container's loopback resolves to. The
	// fake dials it for every accepted direct-tcpip request, whatever the
	// requested port, so a test can tell it from any host service.
	loopbackAddr string

	mu      sync.Mutex
	envs    []string
	dials   []string
	signals []string
	terms   []string
	windows []uint32
}

func newFakeContainer(t testing.TB) *fakeContainer {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}

	return &fakeContainer{t: t, hostKey: signer}
}

// Open implements Backend.
func (f *fakeContainer) Open(ctx context.Context, d Decision) (*BackendConn, error) {
	f.opens.Add(1)
	if hook := f.loadOpenHook(); hook != nil {
		if err := hook(ctx, d); err != nil {
			return nil, err
		}
	}
	srvSide, cliSide, err := socketPair()
	if err != nil {
		return nil, err
	}
	cfg := &ssh.ServerConfig{NoClientAuth: true}
	cfg.AddHostKey(f.hostKey)
	go f.acceptOne(srvSide, cfg)
	conn, chans, reqs, err := ssh.NewClientConn(cliSide, "fake", &ssh.ClientConfig{
		User:            d.Grant.RunAsUser,
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // in-memory test peer
	})
	if err != nil {
		return nil, err
	}

	return NewBackendConn(ssh.NewClient(conn, chans, reqs), func() error {
		if hook := f.loadCloseHook(); hook != nil {
			hook()
		}
		f.closes.Add(1)

		return nil
	}), nil
}

// setOpenHook publishes h under mu, the lock Open reads it with. Tests still
// set it before the first grant so no connection can see a half-built
// harness, but a late call is race free instead of undefined.
func (f *fakeContainer) setOpenHook(h func(ctx context.Context, d Decision) error) {
	f.mu.Lock()
	f.openHook = h
	f.mu.Unlock()
}

func (f *fakeContainer) loadOpenHook() func(ctx context.Context, d Decision) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.openHook
}

// setCloseHook publishes h under mu, like setOpenHook.
func (f *fakeContainer) setCloseHook(h func()) {
	f.mu.Lock()
	f.closeHook = h
	f.mu.Unlock()
}

func (f *fakeContainer) loadCloseHook() func() {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.closeHook
}

// socketPair returns two connected loopback sockets. net.Pipe cannot be used:
// both SSH peers write their version line first and it is unbuffered.
func socketPair() (net.Conn, net.Conn, error) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = ln.Close() }()
	type result struct {
		c   net.Conn
		err error
	}
	accepted := make(chan result, 1)
	go func() {
		c, err := ln.Accept()
		accepted <- result{c, err}
	}()
	client, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		return nil, nil, err
	}
	r := <-accepted
	if r.err != nil {
		_ = client.Close()

		return nil, nil, r.err
	}

	return r.c, client, nil
}

// gatewayEnv is a running Server on a loopback port with an in-memory policy.
type gatewayEnv struct {
	t      testing.TB
	srv    *Server
	addr   string
	fc     *fakeContainer
	policy *Policy
	mu     sync.Mutex
}

type testGrant struct {
	Grant  Grant
	Signer ssh.Signer
}

func newGatewayEnv(t testing.TB, mod func(*ServerOptions)) *gatewayEnv {
	t.Helper()
	fc := newFakeContainer(t)
	p := mustPolicy(t)
	p.SetEnabled(true)
	hostKey := fc.hostKey
	opts := ServerOptions{HostKey: hostKey, Policy: p, Backend: fc}
	if mod != nil {
		mod(&opts)
	}
	srv, err := NewServer(opts)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ln)
	}()
	t.Cleanup(func() {
		_ = srv.Close()
		<-done
	})

	return &gatewayEnv{t: t, srv: srv, addr: ln.Addr().String(), fc: fc, policy: p}
}

// mutate edits a copy of the policy and applies it, like the worker does.
func (e *gatewayEnv) mutate(fn func(*Policy)) uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	next := e.policy.Clone()
	fn(next)
	e.policy = next

	return e.srv.ApplyPolicy(next)
}

// grant adds an enabled grant on an enabled workspace and applies it.
func (e *gatewayEnv) grant(uid string) testGrant {
	e.t.Helper()
	spec, signer := testSpec(e.t, uid)
	var g Grant
	e.mutate(func(p *Policy) {
		var err error
		if g, err = p.AddGrant(spec, testNow); err != nil {
			e.t.Fatal(err)
		}
		p.SetWorkspaceEnabled(spec.Context, uid, true)
	})

	return testGrant{Grant: g, Signer: signer}
}

func (e *gatewayEnv) dial(user string, signer ssh.Signer) (*ssh.Client, error) {
	return ssh.Dial("tcp", e.addr, &ssh.ClientConfig{
		User:            user,
		Auth:            []ssh.AuthMethod{ssh.PublicKeys(signer)},
		HostKeyCallback: ssh.InsecureIgnoreHostKey(), //nolint:gosec // loopback test peer
		Timeout:         5 * time.Second,
	})
}

func (e *gatewayEnv) dialGrant(g testGrant) *ssh.Client {
	e.t.Helper()
	c, err := e.dial(g.Grant.ID, g.Signer)
	if err != nil {
		e.t.Fatalf("dial: %v", err)
	}
	e.t.Cleanup(func() { _ = c.Close() })

	return c
}

func eventually(t testing.TB, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

var errTestBackend = errors.New("backend refused")

func (f *fakeContainer) record(dst *[]string, v string) {
	f.mu.Lock()
	*dst = append(*dst, v)
	f.mu.Unlock()
}

func (f *fakeContainer) list(src *[]string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string{}, *src...)
}

func (f *fakeContainer) acceptOne(c net.Conn, cfg *ssh.ServerConfig) {
	sc, chans, reqs, err := ssh.NewServerConn(c, cfg)
	if err != nil {
		return
	}
	defer func() { _ = sc.Close() }()
	go ssh.DiscardRequests(reqs)
	for nc := range chans {
		go f.serveChannel(nc)
	}
}

func (f *fakeContainer) serveChannel(nc ssh.NewChannel) {
	switch nc.ChannelType() {
	case "session":
		ch, reqs, err := nc.Accept()
		if err != nil {
			return
		}
		f.serveSession(ch, reqs)
	case "direct-tcpip":
		f.serveTCPIP(nc)
	default:
		_ = nc.Reject(ssh.UnknownChannelType, "no")
	}
}

func (f *fakeContainer) serveTCPIP(nc ssh.NewChannel) {
	var p tcpipPayload
	if err := ssh.Unmarshal(nc.ExtraData(), &p); err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, "bad payload")

		return
	}
	f.record(&f.dials, p.Host)
	target, err := net.Dial("tcp", f.loopbackAddr)
	if err != nil {
		_ = nc.Reject(ssh.ConnectionFailed, "refused")

		return
	}
	ch, reqs, err := nc.Accept()
	if err != nil {
		_ = target.Close()

		return
	}
	go ssh.DiscardRequests(reqs)
	var wg sync.WaitGroup
	wg.Go(func() { _, _ = io.Copy(target, ch); _ = target.Close() })
	wg.Go(func() { _, _ = io.Copy(ch, target); _ = ch.CloseWrite() })
	wg.Wait()
	_ = ch.Close()
}

func (f *fakeContainer) serveSession(ch ssh.Channel, reqs <-chan *ssh.Request) {
	defer func() { _ = ch.Close() }()
	for r := range reqs {
		f.sessionRequest(ch, r)
	}
}

// sessionRequest handles one request. A started program runs on its own
// goroutine so later requests such as window-change are still served.
func (f *fakeContainer) sessionRequest(ch ssh.Channel, r *ssh.Request) {
	switch r.Type {
	case reqEnv:
		var e envPayload
		_ = ssh.Unmarshal(r.Payload, &e)
		f.record(&f.envs, e.Name)
	case reqPty:
		var p ptyPayload
		_ = ssh.Unmarshal(r.Payload, &p)
		f.record(&f.terms, p.Term)
	case reqWindowChange:
		var w struct{ Columns, Rows, Width, Height uint32 }
		_ = ssh.Unmarshal(r.Payload, &w)
		f.mu.Lock()
		f.windows = append(f.windows, w.Columns, w.Rows)
		f.mu.Unlock()
	case reqSignal:
		var s stringPayload
		_ = ssh.Unmarshal(r.Payload, &s)
		f.record(&f.signals, s.Value)
	case reqExec, reqShell, reqSubsystem:
		if f.refuseStart.CompareAndSwap(true, false) {
			replyTo(r, false)

			return
		}
		replyTo(r, true)
		go func() {
			f.runProgram(ch, r)
			_ = ch.Close()
		}()

		return
	default:
		replyTo(r, false)

		return
	}
	replyTo(r, true)
}

func (f *fakeContainer) runProgram(ch ssh.Channel, r *ssh.Request) {
	var arg stringPayload
	_ = ssh.Unmarshal(r.Payload, &arg)
	switch {
	case r.Type == reqSubsystem:
		if srv, err := sftp.NewServer(ch); err == nil {
			_ = srv.Serve()
		}
	case r.Type == reqShell:
		f.runShell(ch)
	case arg.Value == "echo":
		_, _ = io.WriteString(ch, "out")
		_, _ = io.WriteString(ch.Stderr(), "err")
		f.exit(ch, 3)
	case arg.Value == "cat":
		_, _ = io.Copy(ch, ch)
		f.exit(ch, 0)
	case strings.HasPrefix(arg.Value, "sleep"):
		_, _ = io.Copy(io.Discard, ch)
	}
}

func (f *fakeContainer) runShell(ch ssh.Channel) {
	buf := make([]byte, 256)
	for {
		n, err := ch.Read(buf)
		if n > 0 {
			_, _ = ch.Write([]byte(strings.ToUpper(string(buf[:n]))))
		}
		if err != nil {
			break
		}
	}
	f.exit(ch, 0)
}

func (f *fakeContainer) exit(ch ssh.Channel, code uint32) {
	_ = ch.CloseWrite()
	_, _ = ch.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{code}))
}
