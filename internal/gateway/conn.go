package gateway

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
	"golang.org/x/crypto/ssh"
)

const (
	phaseConnecting int32 = iota
	phaseConnected

	keepAliveRequest      = "keepalive@openssh.com"
	defaultKeepAliveProbe = 10 * time.Second

	channelSession = "session"

	// refusalLinger bounds how long a connection with a refused backend
	// stays open to deliver its message.
	refusalLinger = 5 * time.Second
)

// ConnInfo describes one live connection for owner tools.
type ConnInfo struct {
	ID              string    `json:"id"`
	GrantID         string    `json:"grantId"`
	GrantGeneration uint64    `json:"grantGeneration"`
	WorkspaceGen    uint64    `json:"workspaceGeneration"`
	Context         string    `json:"context"`
	WorkspaceUID    string    `json:"workspaceUid"`
	Fingerprint     string    `json:"fingerprint"`
	RemoteAddress   string    `json:"remoteAddress"`
	StartedAt       time.Time `json:"startedAt"`
	Phase           string    `json:"phase"`
}

// connection is one authenticated client with its own backend.
type connection struct {
	id       string
	srv      *Server
	sc       *ssh.ServerConn
	decision Decision
	started  time.Time
	phase    atomic.Int32

	ctx    context.Context
	cancel context.CancelFunc

	channels slots
	ready    chan struct{}
	refused  chan struct{}
	// transportDown closes once close has dropped the SSH transport.
	transportDown chan struct{}

	mu      sync.Mutex
	backend *BackendConn
	closed  bool
	reason  string
	refusal string

	// teardown tracks the backend close, which can wait on the container
	// chain. run waits for it so the server wait group covers it.
	teardown sync.WaitGroup
}

func newConnection(s *Server, sc *ssh.ServerConn, d Decision) *connection {
	id, _ := randomHex(8)
	ctx, cancel := context.WithCancel(context.Background())

	return &connection{
		id:            "c-" + id,
		srv:           s,
		sc:            sc,
		decision:      d,
		started:       time.Now(),
		ctx:           ctx,
		cancel:        cancel,
		channels:      newSlots(s.limits.MaxChannels),
		ready:         make(chan struct{}),
		refused:       make(chan struct{}),
		transportDown: make(chan struct{}),
	}
}

func (c *connection) info() ConnInfo {
	phase := "connecting"
	if c.phase.Load() == phaseConnected {
		phase = "connected"
	}

	return ConnInfo{
		ID:              c.id,
		GrantID:         c.decision.Grant.ID,
		GrantGeneration: c.decision.GrantGeneration,
		WorkspaceGen:    c.decision.WorkspaceGeneration,
		Context:         c.decision.Grant.Context,
		WorkspaceUID:    c.decision.Grant.WorkspaceUID,
		Fingerprint:     c.decision.AuthenticatedKeyHash,
		RemoteAddress:   c.sc.RemoteAddr().String(),
		StartedAt:       c.started,
		Phase:           phase,
	}
}

// close tears the connection down: it cancels backend startup, drops the SSH
// transport and then closes the backend in the background. The guest is cut
// off before the slow backend close, and a caller such as ApplyPolicy never
// waits on it. It is safe to call repeatedly: a repeat caller returns only
// after the first one has dropped the transport, so a revocation never
// returns while the guest can still send.
func (c *connection) close(reason string) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		<-c.transportDown

		return
	}
	c.closed = true
	c.reason = reason
	backend := c.backend
	if backend != nil {
		c.teardown.Add(1)
	}
	c.mu.Unlock()

	c.cancel()
	_ = c.sc.Close()
	close(c.transportDown)
	if backend != nil {
		go func() {
			defer c.teardown.Done()
			_ = backend.Close()
		}()
	}
}

// run serves the connection until the client or the owner ends it.
func (c *connection) run(chans <-chan ssh.NewChannel, reqs <-chan *ssh.Request) {
	log.Debugf("gateway connection %s opened for grant %s uid %s from %s",
		c.id, c.decision.Grant.ID, c.decision.Grant.WorkspaceUID, c.sc.RemoteAddr())
	var wg sync.WaitGroup
	wg.Go(func() { c.serveGlobalRequests(reqs) })
	wg.Go(c.keepAliveLoop)
	wg.Go(c.startBackend)
	c.acceptChannels(chans, &wg)
	c.close("client closed")
	wg.Wait()
	c.teardown.Wait()
	c.mu.Lock()
	reason := c.reason
	c.mu.Unlock()
	log.Debugf("gateway connection %s closed after %s: %s",
		c.id, time.Since(c.started).Round(time.Second), reason)
}

// startBackend opens the final per-user connection once the fresh policy
// check passes. Failure ends the whole connection.
func (c *connection) startBackend() {
	if err := c.srv.Policy().Recheck(c.decision); err != nil {
		c.close(closeReasonFor(err))

		return
	}
	bc, err := c.srv.backend.Open(c.ctx, c.decision)
	if err != nil {
		log.Warnf("gateway backend for connection %s failed: %v", c.id, err)
		if g, ok := errors.AsType[*GuestError](err); ok {
			c.refuse(g.Message)

			return
		}
		c.close("backend failed")

		return
	}
	if !c.adoptBackend(bc) {
		return
	}
	go func() {
		_ = bc.Client.Wait()
		c.close("backend closed")
	}()
}

// refuse keeps the connection up for a short time so every channel is answered
// with msg instead of a silent close.
func (c *connection) refuse(msg string) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()

		return
	}
	c.refusal = msg
	c.mu.Unlock()
	close(c.refused)
	time.AfterFunc(refusalLinger, func() { c.close("backend refused") })
}

func (c *connection) refusalMessage() string {
	c.mu.Lock()
	defer c.mu.Unlock()

	return c.refusal
}

// adoptBackend attaches bc unless the connection was closed or revoked while
// the backend was starting.
func (c *connection) adoptBackend(bc *BackendConn) bool {
	if err := c.srv.Policy().Recheck(c.decision); err != nil {
		_ = bc.Close()
		c.close(closeReasonFor(err))

		return false
	}
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		_ = bc.Close()

		return false
	}
	c.backend = bc
	c.mu.Unlock()
	c.phase.Store(phaseConnected)
	close(c.ready)

	return true
}

// backendClient waits for the backend and returns its client.
func (c *connection) backendClient() *ssh.Client {
	select {
	case <-c.ready:
	case <-c.ctx.Done():
		return nil
	case <-c.refused:
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.backend == nil {
		return nil
	}

	return c.backend.Client
}

func closeReasonFor(err error) string {
	if d, ok := errors.AsType[*DenyError](err); ok {
		return "access changed: " + string(d.Reason)
	}

	return "access changed"
}

// serveGlobalRequests answers keepalive locally and refuses everything else,
// including tcpip-forward, which this gateway never supports.
func (c *connection) serveGlobalRequests(reqs <-chan *ssh.Request) {
	for r := range reqs {
		if r.Type == keepAliveRequest {
			_ = r.Reply(true, nil)

			continue
		}
		log.Debugf("gateway connection %s refused global request %q", c.id, r.Type)
		if r.WantReply {
			_ = r.Reply(false, nil)
		}
	}
}

// keepAliveLoop probes the client and closes the connection after too many
// missed replies. A short idle timeout is not used as a liveness check.
func (c *connection) keepAliveLoop() {
	ticker := time.NewTicker(c.srv.keepAlive)
	defer ticker.Stop()
	var inflight chan error
	failures := 0
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-ticker.C:
			if c.probe(&inflight) {
				failures = 0

				continue
			}
			failures++
			if failures >= c.srv.keepAliveMax {
				c.close("keepalive failed")

				return
			}
		}
	}
}

// probe waits up to the probe timeout for the client to answer the
// outstanding keepalive request and sends one first when none is pending. A
// request still unanswered is waited for again instead of being queued behind:
// a second request would sit on the SSH mux lock unsent, and its timer would
// count a miss against time it never had on the wire.
func (c *connection) probe(inflight *chan error) bool {
	if *inflight == nil {
		reply := make(chan error, 1)
		go func() {
			_, _, err := c.sc.SendRequest(keepAliveRequest, true, nil)
			reply <- err
		}()
		*inflight = reply
	}
	timer := time.NewTimer(c.srv.keepProbe)
	defer timer.Stop()
	select {
	case err := <-*inflight:
		*inflight = nil

		return err == nil
	case <-timer.C:
		return false
	case <-c.ctx.Done():
		return true
	}
}

// acceptChannels admits channels one at a time. Every channel is checked
// against the current policy first, then against the per-connection limit.
func (c *connection) acceptChannels(chans <-chan ssh.NewChannel, wg *sync.WaitGroup) {
	for nc := range chans {
		if err := c.srv.Policy().Recheck(c.decision); err != nil {
			_ = nc.Reject(ssh.Prohibited, "access revoked")
			c.close(closeReasonFor(err))

			continue
		}
		c.dispatch(nc, wg)
	}
}

func (c *connection) dispatch(nc ssh.NewChannel, wg *sync.WaitGroup) {
	kind := nc.ChannelType()
	if kind != channelSession && kind != "direct-tcpip" {
		log.Debugf("gateway connection %s refused channel type %q", c.id, kind)
		_ = nc.Reject(ssh.UnknownChannelType, "unsupported channel type")

		return
	}
	if !c.channels.tryAcquire() {
		_ = nc.Reject(ssh.ResourceShortage, "too many channels")

		return
	}
	wg.Go(func() {
		defer c.channels.release()
		c.serveChannel(nc, kind)
	})
}

func (c *connection) serveChannel(nc ssh.NewChannel, kind string) {
	client := c.backendClient()
	if client == nil {
		c.refuseChannel(nc, kind)

		return
	}
	if kind == channelSession {
		bridgeSession(nc, client)

		return
	}
	bridgeDirectTCPIP(nc, client)
}
