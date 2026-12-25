//go:build !windows

package daemonsocket

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// ListenUnix binds a Unix domain socket at addr with the requested file mode.
// It fails if another listener is already accepting connections on addr,
// removes stale socket files, and creates missing parent directories.
func ListenUnix(addr string, perm os.FileMode) (net.Listener, error) {
	if limit := len(syscall.RawSockaddrUnix{}.Path) - 1; len(addr) > limit {
		return nil, fmt.Errorf(
			"%s: socket path is %d bytes and this system allows %d; use a shorter path",
			addr, len(addr), limit,
		)
	}
	conn, err := (&net.Dialer{}).DialContext(context.Background(), "unix", addr)
	if err == nil {
		_ = conn.Close()
		return nil, fmt.Errorf("%s: address already in use", addr)
	}
	_ = os.Remove(addr)

	sockDir := filepath.Dir(addr)
	if _, err := os.Stat(sockDir); errors.Is(err, os.ErrNotExist) {
		//nolint:gosec // socket directory permissions match daemon socket requirements
		_ = os.MkdirAll(sockDir, 0o755)
	}
	umask := syscall.Umask(0o077)
	pipe, err := (&net.ListenConfig{}).Listen(context.Background(), "unix", addr)
	syscall.Umask(umask)
	if err != nil {
		return nil, err
	}
	// #nosec G302 -- the caller chooses 0600 or 0666
	if err := os.Chmod(addr, perm); err != nil {
		_ = pipe.Close()
		return nil, fmt.Errorf("restrict socket permissions: %w", err)
	}
	return pipe, nil
}
