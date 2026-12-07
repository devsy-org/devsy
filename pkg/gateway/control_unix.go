//go:build !windows

package gateway

import (
	"context"
	"fmt"
	"net"
	"os"

	"github.com/devsy-org/devsy/internal/daemonsocket"
)

const controlSocketMode = 0o600

// maxSocketPath is the portable limit for a Unix socket path.
const maxSocketPath = 100

// listenControl binds the control socket inside the private directory with
// mode 0600. The listing daemon's world-accessible socket is not reused.
func (s *Store) listenControl() (net.Listener, error) {
	path := s.ControlPath()
	if len(path) > maxSocketPath {
		return nil, fmt.Errorf("gateway directory path is too long for a control socket: %s", path)
	}
	ln, err := daemonsocket.ListenUnix(path, controlSocketMode)
	if err != nil {
		return nil, fmt.Errorf("listen on control socket: %w", err)
	}
	if err := verifySocketMode(path); err != nil {
		_ = ln.Close()

		return nil, err
	}

	return ln, nil
}

func verifySocketMode(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if info.Mode().Perm() != controlSocketMode {
		return fmt.Errorf(
			"control socket mode is %o, want %o",
			info.Mode().Perm(),
			controlSocketMode,
		)
	}

	return nil
}

func (s *Store) dialControl(ctx context.Context) (net.Conn, error) {
	var d net.Dialer

	return d.DialContext(ctx, "unix", s.ControlPath())
}
