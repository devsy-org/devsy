package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/egress/channel"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

const (
	socketName         = "events.sock"
	socketProbeTimeout = 200 * time.Millisecond
)

// EventsSocketPath returns the path where the pool must listen before Spawn.
func (p *Provider) EventsSocketPath(pool, id string) (string, error) {
	if err := checkPool(context.Background(), pool); err != nil {
		return "", err
	}
	if !session.OwnsID(pool, id) {
		return "", provider.ErrInvalidSession
	}
	dirs := p.eventDirs(scope{pool: pool, session: id})
	path := filepath.Join(dirs[len(dirs)-1], socketName)
	if !validBindPath(path) {
		return "", errors.New("egress event socket needs a clean absolute bind path")
	}
	if err := channel.CheckSocketPathLength(path); err != nil {
		return "", err
	}
	return path, nil
}

// OpenEventsChannel opens the provider's private socket before Spawn and Start.
// Use hub.Wait with WithEgressReadiness, pass the socket to Spawn in the egress
// spec, and close the channel before Reclaim when reusing the session. Reclaim
// only removes stale sockets and leaves live sockets for the channel to close.
func (p *Provider) OpenEventsChannel(
	hub *channel.Hub, pool, sessionID string, sink channel.Sink,
) (*channel.Channel, error) {
	path, err := p.EventsSocketPath(pool, sessionID)
	if err != nil {
		return nil, err
	}
	unlock, err := p.locks.lock(context.Background(), sessionID)
	if err != nil {
		return nil, err
	}
	defer unlock()
	s := scope{pool: pool, session: sessionID}
	if err := applyPrivateDirs(p.eventDirs(s), ensurePrivateDir); err != nil {
		return nil, fmt.Errorf("prepare egress socket directory: %w", err)
	}
	ch, err := hub.Open(sessionID, path, sink)
	if err != nil {
		return nil, fmt.Errorf("open egress channel (Reclaim removes stale sockets): %w", err)
	}
	return ch, nil
}

func (p *Provider) eventDirs(s scope) []string {
	sum := sha256.Sum256([]byte(s.pool + "\x00" + s.session))
	events := filepath.Join(p.stateDir, "ev")
	return []string{p.stateDir, events, filepath.Join(events, hex.EncodeToString(sum[:8]))}
}

func (p *Provider) removeEgressSocket(s scope, enforced bool) error {
	dirs := p.eventDirs(s)
	if err := checkPrivateDir(dirs[0]); err != nil {
		if !enforced || errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("locate egress socket directory: %w", err)
	}
	if err := applyPrivateDirs(dirs[1:], checkPrivateDir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return fmt.Errorf("locate egress socket directory: %w", err)
	}
	return removeSocketDir(dirs[len(dirs)-1])
}

func removeSocketDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("list egress socket directory: %w", err)
	}
	for _, entry := range entries {
		if entry.Name() != socketName {
			return errors.New("unexpected file in egress socket directory")
		}
	}
	if gone, err := removeStaleEventsSocket(filepath.Join(dir, socketName)); err != nil || !gone {
		return err
	}
	return removeSocketPath(dir, "egress socket directory")
}

func removeStaleEventsSocket(path string) (bool, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("locate egress socket: %w", err)
	}
	if info.Mode().Type() != os.ModeSocket {
		return false, errors.New("egress event path is not a Unix socket")
	}
	if !socketRefusesConnections(path) {
		return false, nil
	}
	err = removeSocketPath(path, "egress socket")
	return err == nil, err
}

func socketRefusesConnections(path string) bool {
	conn, err := net.DialTimeout("unix", path, socketProbeTimeout)
	if err == nil {
		_ = conn.Close()
	}
	return errors.Is(err, syscall.ECONNREFUSED)
}

func removeSocketPath(path, description string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", description, err)
	}
	return nil
}
