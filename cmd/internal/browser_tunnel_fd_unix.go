//go:build !windows

package cmdinternal

import (
	"errors"
	"fmt"
	"syscall"
)

// requireSocketFD refuses descriptors that are not open sockets, so a bad
// --inherit-listener value cannot make the helper close an unrelated fd.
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
