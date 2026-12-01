//go:build linux || darwin

package daemon

import (
	"errors"
	"net"
)

func peerUID(conn net.Conn) (uid int64, err error) {
	unixConn, ok := conn.(*net.UnixConn)
	if !ok {
		return 0, errors.New("pool requires a Unix peer")
	}
	raw, err := unixConn.SyscallConn()
	if err != nil {
		return 0, err
	}
	if controlErr := raw.Control(
		func(fd uintptr) { uid, err = socketUID(int(fd)) },
	); controlErr != nil {
		return 0, controlErr
	}
	return uid, err
}
