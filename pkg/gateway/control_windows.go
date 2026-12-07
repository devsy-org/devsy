//go:build windows

package gateway

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"path/filepath"
	"strings"

	"github.com/Microsoft/go-winio"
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

	return winio.DialPipeContext(ctx, name)
}
