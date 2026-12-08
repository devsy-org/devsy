//go:build windows

package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

// pipeName scopes the pipe to the current user and the canonical gateway
// directory, so separate Devsy homes get separate pipes.
func (s *Store) pipeName() (string, error) {
	sid, err := OwnerSID()
	if err != nil {
		return "", err
	}
	dir, err := filepath.EvalSymlinks(s.dir)
	if err != nil {
		dir = s.dir
	}
	sum := sha256.Sum256([]byte(sid + "|" + strings.ToLower(filepath.Clean(dir))))

	return `\\.\pipe\devsy-gateway-` + hex.EncodeToString(sum[:8]), nil
}

// listenControl opens a named pipe whose DACL grants access to the current
// user only.
func (s *Store) listenControl() (net.Listener, error) {
	name, err := s.pipeName()
	if err != nil {
		return nil, err
	}
	sid, err := OwnerSID()
	if err != nil {
		return nil, err
	}
	ln, err := winio.ListenPipe(name, &winio.PipeConfig{
		SecurityDescriptor: fmt.Sprintf("D:P(A;;GA;;;%s)", sid),
	})
	if err != nil {
		return nil, fmt.Errorf("listen on control pipe: %w", err)
	}

	return ln, nil
}

func (s *Store) dialControl(ctx context.Context) (net.Conn, error) {
	name, err := s.pipeName()
	if err != nil {
		return nil, err
	}

	// Identification level: whoever answers cannot act as this user.
	conn, err := winio.DialPipeAccessImpLevel(
		ctx, name, windows.GENERIC_READ|windows.GENERIC_WRITE, winio.PipeImpLevelIdentification,
	)
	if err != nil {
		return nil, err
	}
	// The listener's DACL limits who may connect, not who may create the
	// name. While the worker is stopped another account could create it, so
	// a control request goes only to a pipe this user owns.
	if err := requireOwnedPipe(conn); err != nil {
		_ = conn.Close()

		return nil, err
	}

	return conn, nil
}

func requireOwnedPipe(conn net.Conn) error {
	h, ok := conn.(interface{ Fd() uintptr })
	if !ok {
		return errors.New("control pipe handle is unavailable, cannot verify its owner")
	}
	sd, err := windows.GetSecurityInfo(
		windows.Handle(h.Fd()), windows.SE_KERNEL_OBJECT, windows.OWNER_SECURITY_INFORMATION,
	)
	if err != nil {
		return fmt.Errorf("read control pipe owner: %w", err)
	}
	owner, _, err := sd.Owner()
	if err != nil {
		return fmt.Errorf("read control pipe owner: %w", err)
	}
	if err := checkOwner(owner); err != nil {
		return fmt.Errorf("control pipe: %w", err)
	}

	return nil
}
