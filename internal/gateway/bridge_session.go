package gateway

import (
	"sync"
	"sync/atomic"

	"golang.org/x/crypto/ssh"
)

// sessionBridge joins one guest session channel to one backend session
// channel on the final per-user client.
type sessionBridge struct {
	guest   ssh.Channel
	backend ssh.Channel
	started atomic.Bool
	// reqMu is held while one guest request is forwarded and answered, so the
	// bridge can tell that no reply is still owed before it closes the guest
	// channel.
	reqMu sync.Mutex
}

func bridgeSession(nc ssh.NewChannel, backend channelOpener) {
	bch, breqs, err := backend.OpenChannel(channelSession, nil)
	if err != nil {
		rejectOpen(nc, err)

		return
	}
	gch, greqs, err := nc.Accept()
	if err != nil {
		_ = bch.Close()

		return
	}
	b := &sessionBridge{guest: gch, backend: bch}
	b.run(greqs, breqs)
}

// run pumps data and requests until either side ends. Exit status and
// signals reach the guest only after all output was delivered.
func (b *sessionBridge) run(greqs, breqs <-chan *ssh.Request) {
	guestDone := make(chan struct{})
	backendDone := make(chan struct{})
	var exits []*ssh.Request
	go func() {
		defer close(guestDone)
		b.pumpGuestRequests(greqs)
	}()
	go func() {
		defer close(backendDone)
		exits = b.collectBackendRequests(breqs)
	}()
	go func() { _ = copyThenCloseWrite(b.backend, b.guest) }()

	var out sync.WaitGroup
	out.Go(func() { _ = copyBounded(b.guest, b.backend) })
	out.Go(func() { _ = copyBounded(b.guest.Stderr(), b.backend.Stderr()) })

	select {
	case <-guestDone:
		_ = b.backend.Close()
		<-backendDone
	case <-backendDone:
	}
	// A program that finishes at once can end the backend channel before the
	// reply to the request that started it reached the guest. Closing first
	// would turn that reply into EOF for the client.
	b.reqMu.Lock()
	b.reqMu.Unlock() //nolint:staticcheck // barrier: wait for the in-flight reply
	// EOF is sent only after both output streams are drained: the SSH
	// library does not lock CloseWrite against concurrent writers.
	out.Wait()
	_ = b.guest.CloseWrite()
	for _, r := range exits {
		_, _ = b.guest.SendRequest(r.Type, false, r.Payload)
	}
	_ = b.guest.Close()
	_ = b.backend.Close()
	<-guestDone
}

// pumpGuestRequests validates and forwards guest requests in order. A second
// shell, exec or subsystem is refused so a session starts one program.
func (b *sessionBridge) pumpGuestRequests(reqs <-chan *ssh.Request) {
	for r := range reqs {
		b.reqMu.Lock()
		b.handleGuestRequest(r)
		b.reqMu.Unlock()
	}
}

func (b *sessionBridge) handleGuestRequest(r *ssh.Request) {
	if r.Type == keepAliveRequest {
		replyTo(r, true)

		return
	}
	if err := validateSessionRequest(r.Type, r.Payload); err != nil {
		replyTo(r, false)

		return
	}
	if unansweredSignal(r) {
		replyTo(r, false)

		return
	}
	if startRequest(r.Type) && !b.started.CompareAndSwap(false, true) {
		replyTo(r, false)

		return
	}
	ok, _ := b.forward(r)
	if !ok && startRequest(r.Type) {
		// A refused start leaves the slot free for a retry.
		b.started.Store(false)
	}
	replyTo(r, ok)
}

// unansweredSignal reports a signal that wants a reply. The final server
// buffers a signal and never answers it, so a forwarded reply request would
// wait forever and pin the channel.
func unansweredSignal(r *ssh.Request) bool {
	return r.Type == reqSignal && r.WantReply
}

// forward relays a validated request and reports the backend's answer.
func (b *sessionBridge) forward(r *ssh.Request) (bool, error) {
	ok, err := b.backend.SendRequest(r.Type, r.WantReply, r.Payload)
	if !r.WantReply {
		return true, err
	}

	return ok && err == nil, err
}

func replyTo(r *ssh.Request, ok bool) {
	if r.WantReply {
		_ = r.Reply(ok, nil)
	}
}

// collectBackendRequests gathers exit-status and exit-signal for delivery
// after the output. Every other backend request is refused.
func (b *sessionBridge) collectBackendRequests(reqs <-chan *ssh.Request) []*ssh.Request {
	var exits []*ssh.Request
	for r := range reqs {
		if (r.Type == "exit-status" || r.Type == "exit-signal") &&
			len(r.Payload) <= maxExitPayload {
			exits = append(exits, r)

			continue
		}
		replyTo(r, false)
	}

	return exits
}
