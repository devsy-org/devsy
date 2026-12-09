package gateway

import (
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
	sshserver "github.com/devsy-org/devsy/pkg/ssh/server"
	"golang.org/x/crypto/ssh"
)

const (
	extPublicKey = "devsy-gateway-key"
	maxAuthTries = 3
	serverBanner = "SSH-2.0-devsy-gateway"
)

var errAuthFailed = errors.New("authentication failed")

// ServerOptions configures a Server.
type ServerOptions struct {
	HostKey ssh.Signer
	Policy  *Policy
	Backend Backend
	Limits  Limits

	// KeepAliveInterval and KeepAliveMax default to the shared SSH server
	// keepalive settings.
	KeepAliveInterval time.Duration
	KeepAliveMax      int
	// KeepAliveProbe bounds one keepalive round trip. Default 10 seconds.
	KeepAliveProbe time.Duration
}

// Server is the public SSH listener. It authenticates public keys against
// the policy, opens one final per-user backend per connection and bridges
// channels to it. It runs no commands itself.
type Server struct {
	backend Backend
	limits  Limits
	config  *ssh.ServerConfig
	policy  atomic.Pointer[Policy]

	keepAlive    time.Duration
	keepAliveMax int
	keepProbe    time.Duration

	handshakes slots
	conns      slots

	mu   sync.Mutex
	live map[string]*connection
	// grantConns counts live connections per grant ID, guarded by mu.
	grantConns map[string]int
	listeners  map[net.Listener]struct{}
	// pending holds accepted sockets that have not finished the handshake.
	pending map[net.Conn]struct{}
	closed  bool
	wg      sync.WaitGroup
}

// NewServer builds a Server. HostKey, Policy and Backend are required.
func NewServer(opts ServerOptions) (*Server, error) {
	if opts.HostKey == nil || opts.Policy == nil || opts.Backend == nil {
		return nil, errors.New("gateway server needs a host key, policy and backend")
	}
	limits := opts.Limits.withDefaults()
	s := &Server{
		backend:      opts.Backend,
		limits:       limits,
		keepAlive:    opts.KeepAliveInterval,
		keepAliveMax: opts.KeepAliveMax,
		keepProbe:    opts.KeepAliveProbe,
		handshakes:   newSlots(limits.MaxHandshakes),
		conns:        newSlots(limits.MaxConnections),
		live:         map[string]*connection{},
		grantConns:   map[string]int{},
		listeners:    map[net.Listener]struct{}{},
		pending:      map[net.Conn]struct{}{},
	}
	// Fill only the setting that is missing, so an explicit interval is kept.
	defInterval, defMax := sshserver.KeepAliveConfig()
	if s.keepAlive <= 0 {
		s.keepAlive = defInterval
	}
	if s.keepAliveMax <= 0 {
		s.keepAliveMax = defMax
	}
	if s.keepProbe <= 0 {
		s.keepProbe = defaultKeepAliveProbe
	}
	s.policy.Store(opts.Policy)
	s.config = s.newSSHConfig(opts.HostKey)

	return s, nil
}

// Policy returns the policy currently enforced.
func (s *Server) Policy() *Policy { return s.policy.Load() }

// ApplyPolicy swaps in a new policy and closes every connection it no longer
// authorizes. It returns the generation now enforced.
func (s *Server) ApplyPolicy(p *Policy) uint64 {
	s.policy.Store(p)
	for _, c := range s.snapshot() {
		if err := p.Recheck(c.decision); err != nil {
			c.close(closeReasonFor(err))
		}
	}

	return p.Gateway.Generation
}

// Connections lists live connections.
func (s *Server) Connections() []ConnInfo {
	conns := s.snapshot()
	out := make([]ConnInfo, 0, len(conns))
	for _, c := range conns {
		out = append(out, c.info())
	}

	return out
}

// Disconnect closes one connection by ID.
func (s *Server) Disconnect(id string) bool {
	s.mu.Lock()
	c := s.live[id]
	s.mu.Unlock()
	if c == nil {
		return false
	}
	c.close("disconnected by owner")

	return true
}

// Serve accepts connections on ln until it is closed. It returns nil when
// the listener was closed by Close or CloseListener.
func (s *Server) Serve(ln net.Listener) error {
	if !s.trackListener(ln) {
		_ = ln.Close()

		return net.ErrClosed
	}
	defer s.untrackListener(ln)
	for {
		conn, err := ln.Accept()
		if err != nil {
			return acceptResult(err)
		}
		if !s.admit(conn) {
			_ = conn.Close()

			return nil
		}
		go s.handle(conn)
	}
}

func acceptResult(err error) error {
	if errors.Is(err, net.ErrClosed) {
		return nil
	}

	return fmt.Errorf("accept: %w", err)
}

// Close stops accepting, closes every connection and every socket still in
// its handshake, and waits for cleanup.
func (s *Server) Close() error {
	s.mu.Lock()
	s.closed = true
	lns := make([]net.Listener, 0, len(s.listeners))
	for ln := range s.listeners {
		lns = append(lns, ln)
	}
	handshaking := make([]net.Conn, 0, len(s.pending))
	for raw := range s.pending {
		handshaking = append(handshaking, raw)
	}
	s.mu.Unlock()
	for _, ln := range lns {
		_ = ln.Close()
	}
	for _, raw := range handshaking {
		_ = raw.Close()
	}
	for _, c := range s.snapshot() {
		c.close("gateway stopped")
	}
	s.wg.Wait()

	return nil
}

// admit counts the handler for raw and tracks the socket through its
// handshake. Both happen under the server lock, so Close either sees the
// handler and waits for it, or the socket is refused here.
func (s *Server) admit(raw net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.wg.Add(1)
	s.pending[raw] = struct{}{}

	return true
}

// settle stops tracking raw once its handshake is over. It is idempotent.
func (s *Server) settle(raw net.Conn) {
	s.mu.Lock()
	delete(s.pending, raw)
	s.mu.Unlock()
}

// newSSHConfig allows public-key authentication only. There is no password,
// keyboard-interactive or none method, so an empty policy never opens access.
func (s *Server) newSSHConfig(hostKey ssh.Signer) *ssh.ServerConfig {
	cfg := &ssh.ServerConfig{
		MaxAuthTries:      maxAuthTries,
		ServerVersion:     serverBanner,
		PublicKeyCallback: s.authenticate,
	}
	cfg.AddHostKey(hostKey)

	return cfg
}

// authenticate checks a proposed key against the policy. It starts no
// backend: a client may query keys it cannot sign for.
func (s *Server) authenticate(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
	if _, err := s.Policy().Authorize(meta.User(), key); err != nil {
		log.Debugf("gateway auth refused from %s: %v", meta.RemoteAddr(), err)

		return nil, errAuthFailed
	}

	return &ssh.Permissions{Extensions: map[string]string{
		extPublicKey: base64.StdEncoding.EncodeToString(key.Marshal()),
	}}, nil
}

func (s *Server) snapshot() []*connection {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]*connection, 0, len(s.live))
	for _, c := range s.live {
		out = append(out, c)
	}

	return out
}

func (s *Server) trackListener(ln net.Listener) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.listeners[ln] = struct{}{}

	return true
}

func (s *Server) untrackListener(ln net.Listener) {
	s.mu.Lock()
	delete(s.listeners, ln)
	s.mu.Unlock()
	_ = ln.Close()
}

// handle runs one accepted socket through admission, handshake and service.
func (s *Server) handle(raw net.Conn) {
	defer s.wg.Done()
	defer func() { _ = raw.Close() }()
	defer s.settle(raw)
	if !s.handshakes.tryAcquire() {
		log.Debugf("gateway refused %s: too many handshakes", raw.RemoteAddr())

		return
	}
	hs, err := s.handshake(raw)
	s.handshakes.release()
	s.settle(raw)
	if err != nil {
		log.Debugf("gateway handshake from %s failed: %v", raw.RemoteAddr(), err)

		return
	}
	s.serveConn(hs)
}

// accepted is a connection that completed the SSH handshake.
type accepted struct {
	sc    *ssh.ServerConn
	chans <-chan ssh.NewChannel
	reqs  <-chan *ssh.Request
}

func (s *Server) handshake(raw net.Conn) (accepted, error) {
	_ = raw.SetDeadline(time.Now().Add(s.limits.PreAuthDeadline))
	sc, chans, reqs, err := ssh.NewServerConn(raw, s.config)
	if err != nil {
		return accepted{}, err
	}
	_ = raw.SetDeadline(time.Time{})

	return accepted{sc: sc, chans: chans, reqs: reqs}, nil
}

// serveConn pins the decision, applies the connection limit and registers the
// connection. Anything that fails here closes the transport.
func (s *Server) serveConn(hs accepted) {
	sc := hs.sc
	defer func() { _ = sc.Close() }()
	d, err := s.pin(sc)
	if err != nil {
		log.Debugf("gateway refused %s after handshake: %v", sc.RemoteAddr(), err)

		return
	}
	if !s.conns.tryAcquire() {
		log.Debugf("gateway refused %s: too many connections", sc.RemoteAddr())

		return
	}
	defer s.conns.release()
	if !s.acquireGrant(d.Grant.ID) {
		log.Debugf("gateway refused %s: too many connections for grant %s",
			sc.RemoteAddr(), d.Grant.ID)

		return
	}
	defer s.releaseGrant(d.Grant.ID)
	c := newConnection(s, sc, d)
	if !s.register(c) {
		return
	}
	defer s.unregister(c)
	c.run(hs.chans, hs.reqs)
}

// acquireGrant takes one of the grant's connection slots without blocking.
func (s *Server) acquireGrant(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.grantConns[id] >= s.limits.MaxConnectionsPerGrant {
		return false
	}
	s.grantConns[id]++

	return true
}

func (s *Server) releaseGrant(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.grantConns[id]--; s.grantConns[id] <= 0 {
		delete(s.grantConns, id)
	}
}

// pin repeats the authorization with the authenticated key against the
// freshest policy, so a revocation that landed during the handshake wins.
func (s *Server) pin(sc *ssh.ServerConn) (Decision, error) {
	if sc.Permissions == nil {
		return Decision{}, errAuthFailed
	}
	raw, err := base64.StdEncoding.DecodeString(sc.Permissions.Extensions[extPublicKey])
	if err != nil {
		return Decision{}, errAuthFailed
	}
	key, err := ssh.ParsePublicKey(raw)
	if err != nil {
		return Decision{}, errAuthFailed
	}

	return s.Policy().Authorize(sc.User(), key)
}

func (s *Server) register(c *connection) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	s.live[c.id] = c

	return true
}

func (s *Server) unregister(c *connection) {
	s.mu.Lock()
	delete(s.live, c.id)
	s.mu.Unlock()
}
