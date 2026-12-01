//go:build !windows

package cmdinternal

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"syscall"
)

// requireInheritedListener refuses any descriptor that is not a listening TCP
// stream socket bound to the endpoint the label names. It only inspects the
// fd, so a refused fd is left exactly as it was.
func requireInheritedListener(fd int, label listenerLabel) error {
	if err := requireSocketFD(fd); err != nil {
		return err
	}
	if err := requireStreamSocket(fd); err != nil {
		return err
	}
	// Before the listening check: that one asks TCP-level questions, which a
	// unix-domain socket cannot answer.
	bound, err := boundEndpointOf(fd)
	if err != nil {
		return err
	}
	if err := requireListening(fd); err != nil {
		return err
	}
	return bound.matchLabel(label)
}

func requireSocketFD(fd int) error {
	var st syscall.Stat_t
	if err := syscall.Fstat(fd, &st); err != nil {
		return fmt.Errorf("fstat: %w", err)
	}
	if st.Mode&syscall.S_IFMT != syscall.S_IFSOCK {
		return errors.New("not a socket")
	}
	return nil
}

func requireStreamSocket(fd int) error {
	typ, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_TYPE)
	if err != nil {
		return fmt.Errorf("getsockopt SO_TYPE: %w", err)
	}
	if typ != syscall.SOCK_STREAM {
		return errors.New("not a stream socket")
	}
	return nil
}

func requireListening(fd int) error {
	listening, err := socketIsListening(fd)
	if err != nil {
		return err
	}
	if !listening {
		return errors.New("not a listening socket")
	}
	return nil
}

type boundEndpoint struct {
	ip        netip.Addr
	port      int
	dualStack bool
}

func boundEndpointOf(fd int) (boundEndpoint, error) {
	sa, err := syscall.Getsockname(fd)
	if err != nil {
		return boundEndpoint{}, fmt.Errorf("getsockname: %w", err)
	}
	bound, err := endpointOfSockaddr(sa)
	if err != nil || bound.ip != netip.IPv6Unspecified() {
		return bound, err
	}
	v6Only, err := syscall.GetsockoptInt(fd, syscall.IPPROTO_IPV6, syscall.IPV6_V6ONLY)
	if err != nil {
		return boundEndpoint{}, fmt.Errorf("getsockopt IPV6_V6ONLY: %w", err)
	}
	bound.dualStack = v6Only == 0
	return bound, nil
}

func endpointOfSockaddr(sa syscall.Sockaddr) (boundEndpoint, error) {
	switch a := sa.(type) {
	case *syscall.SockaddrInet4:
		return boundEndpoint{ip: netip.AddrFrom4(a.Addr), port: a.Port}, nil
	case *syscall.SockaddrInet6:
		if a.ZoneId != 0 {
			return boundEndpoint{}, errors.New("scoped IPv6 listener is not supported")
		}
		return boundEndpoint{ip: netip.AddrFrom16(a.Addr).Unmap(), port: a.Port}, nil
	default:
		return boundEndpoint{}, errors.New("not a TCP/IP socket")
	}
}

func (b boundEndpoint) matchLabel(label listenerLabel) error {
	if b.port != label.port || !b.matchesIP(label.ip) {
		return b.mismatch(label.addr)
	}
	return nil
}

func (b boundEndpoint) matchesIP(ip netip.Addr) bool {
	if !ip.IsValid() {
		return b.ip.IsLoopback()
	}
	// Go can use a dual-stack IPv6 socket for an IPv4 wildcard bind.
	return ip == b.ip || (b.dualStack && ip == netip.IPv4Unspecified())
}

func (b boundEndpoint) mismatch(label string) error {
	return fmt.Errorf("bound to %s, which does not match the label %s",
		net.JoinHostPort(b.ip.String(), strconv.Itoa(b.port)), label)
}
