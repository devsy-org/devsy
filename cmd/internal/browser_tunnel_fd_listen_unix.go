//go:build !windows && !darwin && !linux && !freebsd && !openbsd

package cmdinternal

import (
	"fmt"
	"syscall"
)

func socketIsListening(fd int) (bool, error) {
	v, err := syscall.GetsockoptInt(fd, syscall.SOL_SOCKET, syscall.SO_ACCEPTCONN)
	if err != nil {
		return false, fmt.Errorf("getsockopt SO_ACCEPTCONN: %w", err)
	}
	return v != 0, nil
}
