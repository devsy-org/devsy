package docker

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

const socketName = "events.sock"

var errLeaseHeld = errors.New("the session event channel is open elsewhere")

// EventsSocketPath returns the socket path used by OpenEventsChannel.
// Enforced Spawn and Start require a channel opened through OpenEventsChannel.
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
// spec, and close the channel after Reclaim, so the sidecar is gone before the
// server stops. The channel holds a cross-process lease until Close cleans up
// the socket.
func (p *Provider) OpenEventsChannel(
	hub *channel.Hub, pool, sessionID string, sink channel.Sink,
) (*channel.Channel, error) {
	path, err := p.EventsSocketPath(pool, sessionID)
	if err != nil {
		return nil, err
	}
	if _, err := p.poolRoot(pool); err != nil {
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
	return openLeasedEventsChannel(hub, sessionID, path, sink)
}

func openLeasedEventsChannel(
	hub *channel.Hub, sessionID, path string, sink channel.Sink,
) (*channel.Channel, error) {
	l, err := acquireLease(filepath.Dir(path))
	if err != nil {
		return nil, err
	}
	ch, err := hub.Open(sessionID, path, sink, channel.WithOnClosed(l.release))
	if err != nil {
		l.release()
		return nil, fmt.Errorf("open egress channel (Reclaim removes stale sockets): %w", err)
	}
	return ch, nil
}

func (p *Provider) eventDirs(s scope) []string {
	sum := sha256.Sum256([]byte(s.pool + "\x00" + s.session))
	events := filepath.Join(p.stateDir, "ev")
	return []string{p.stateDir, events, filepath.Join(events, hex.EncodeToString(sum[:8]))}
}

func (p *Provider) RemoveEventsDir(pool, sessionID string) error {
	if _, err := p.EventsSocketPath(pool, sessionID); err != nil {
		return err
	}
	return p.removeEgressSocket(scope{pool: pool, session: sessionID}, false)
}

func (p *Provider) requireEventsLease(s scope) error {
	dirs := p.eventDirs(s)
	l, err := probeLease(dirs[len(dirs)-1])
	// Reclaim also takes an exclusive lease. Reclaim and Spawn of the same
	// session must not run concurrently; a Provider serializes them.
	if errors.Is(err, errLeaseHeld) {
		return nil
	}
	if err == nil {
		l.release()
	}
	return errors.Join(
		fmt.Errorf(
			"%w: events channel was not opened with OpenEventsChannel",
			provider.ErrEnforcerUnavailable,
		),
		err,
	)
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
	l, err := acquireLease(dir)
	if errors.Is(err, errLeaseHeld) || errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer l.release()
	return removeLeasedSocketDir(dir)
}

func removeLeasedSocketDir(dir string) error {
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
	if err := removeStaleEventsSocket(filepath.Join(dir, socketName)); err != nil {
		return err
	}
	return removeSocketPath(dir, "egress socket directory")
}

func removeStaleEventsSocket(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("locate egress socket: %w", err)
	}
	if info.Mode().Type() != os.ModeSocket {
		return errors.New("egress event path is not a Unix socket")
	}
	return removeSocketPath(path, "egress socket")
}

func removeSocketPath(path, description string) error {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove %s: %w", description, err)
	}
	return nil
}
