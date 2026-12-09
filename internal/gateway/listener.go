package gateway

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sync"
)

// listenerSlot owns the one public listener and can move it to a new
// endpoint. A bind conflict is an error; the port is never scanned.
type listenerSlot struct {
	listen func(addr string) (net.Listener, error)
	serve  func(net.Listener)

	mu   sync.Mutex
	ln   net.Listener
	addr string
}

func newListenerSlot(serve func(net.Listener)) *listenerSlot {
	return &listenerSlot{serve: serve, listen: listenTCP}
}

func listenTCP(addr string) (net.Listener, error) {
	return net.Listen("tcp", addr)
}

// Addr is the bound address, or empty when no listener is open.
func (s *listenerSlot) Addr() string {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.addr
}

// Bind opens the first listener.
func (s *listenerSlot) Bind(addr string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	ln, err := s.listen(addr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", addr, err)
	}
	s.install(ln, addr)

	return nil
}

// Close stops accepting.
func (s *listenerSlot) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ln != nil {
		_ = s.ln.Close()
	}
	s.ln, s.addr = nil, ""
}

// Replace moves the listener to newAddr and runs commit once the new socket
// is bound. commit persists the new endpoint and must return an error only
// when nothing was committed: if it fails the old endpoint is restored, so an
// error after the new endpoint reached disk would leave the two out of step.
// When the two endpoints overlap on one port the old socket must be closed
// before the new one can bind, so that path closes first and tries to roll back
// on failure. If rollback also fails the slot is left closed and both errors
// are returned.
func (s *listenerSlot) Replace(newAddr string, commit func() error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if newAddr == s.addr {
		return commit()
	}
	if overlaps(s.addr, newAddr) {
		return s.replaceOverlapping(newAddr, commit)
	}

	return s.replaceDisjoint(newAddr, commit)
}

// overlaps reports whether binding b while a is open would conflict: the
// same port, with equal addresses or either one a wildcard.
func overlaps(a, b string) bool {
	pa, errA := netip.ParseAddrPort(a)
	pb, errB := netip.ParseAddrPort(b)
	if errA != nil || errB != nil || pa.Port() != pb.Port() {
		return false
	}

	return pa.Addr() == pb.Addr() || pa.Addr().IsUnspecified() || pb.Addr().IsUnspecified()
}

func (s *listenerSlot) install(ln net.Listener, addr string) {
	s.ln, s.addr = ln, addr
	s.serve(ln)
}

func (s *listenerSlot) replaceDisjoint(newAddr string, commit func() error) error {
	ln, err := s.listen(newAddr)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", newAddr, err)
	}
	if err := commit(); err != nil {
		_ = ln.Close()

		return err
	}
	old := s.ln
	s.install(ln, newAddr)
	if old != nil {
		_ = old.Close()
	}

	return nil
}

func (s *listenerSlot) replaceOverlapping(newAddr string, commit func() error) error {
	oldAddr := s.addr
	if s.ln != nil {
		_ = s.ln.Close()
	}
	s.ln, s.addr = nil, ""
	ln, err := s.listen(newAddr)
	if err != nil {
		return s.restore(oldAddr, fmt.Errorf("listen on %s: %w", newAddr, err))
	}
	if err := commit(); err != nil {
		_ = ln.Close()

		return s.restore(oldAddr, err)
	}
	s.install(ln, newAddr)

	return nil
}

// restore rebinds the previous endpoint after a failed move.
func (s *listenerSlot) restore(oldAddr string, cause error) error {
	ln, err := s.listen(oldAddr)
	if err != nil {
		return errors.Join(cause, fmt.Errorf("restore listener on %s: %w", oldAddr, err))
	}
	s.install(ln, oldAddr)

	return cause
}
