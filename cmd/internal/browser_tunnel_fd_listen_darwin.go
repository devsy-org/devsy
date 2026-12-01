//go:build darwin

package cmdinternal

import (
	"fmt"

	"golang.org/x/sys/unix"
)

// tcpsListen is TCPS_LISTEN from netinet/tcp_fsm.h.
const tcpsListen = 1

// Darwin rejects getsockopt SO_ACCEPTCONN with ENOPROTOOPT, so read the TCP
// state instead.
func socketIsListening(fd int) (bool, error) {
	info, err := unix.GetsockoptTCPConnectionInfo(fd, unix.IPPROTO_TCP, unix.TCP_CONNECTION_INFO)
	if err != nil {
		return false, fmt.Errorf("getsockopt TCP_CONNECTION_INFO: %w", err)
	}
	return info.State == tcpsListen, nil
}
