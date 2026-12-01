//go:build linux || freebsd || openbsd

package cmdinternal

import (
	"fmt"
	"runtime"

	"golang.org/x/sys/unix"
)

// Linux's Multipath TCP protocol number. Go can select it for net.Listen.
const ipprotoMPTCP = 262

func socketIsListening(fd int) (bool, error) {
	protocol, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_PROTOCOL)
	if err != nil {
		return false, fmt.Errorf("getsockopt SO_PROTOCOL: %w", err)
	}
	if !isTCPListenerProtocol(protocol) {
		return false, fmt.Errorf("not a TCP socket (protocol %d)", protocol)
	}
	v, err := unix.GetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_ACCEPTCONN)
	if err != nil {
		return false, fmt.Errorf("getsockopt SO_ACCEPTCONN: %w", err)
	}
	return v != 0, nil
}

func isTCPListenerProtocol(protocol int) bool {
	return protocol == unix.IPPROTO_TCP || (runtime.GOOS == "linux" && protocol == ipprotoMPTCP)
}
