package docker

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/pkg/pool/egress/channel"
)

// OpenEventsChannel opens the provider's private socket before Spawn and Start.
// Use hub.Wait with WithEgressReadiness, pass the socket to Spawn in the egress
// spec, and close the channel after Reclaim.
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
	if err := p.ensureConfigDirs(s); err != nil {
		return nil, err
	}
	ch, err := hub.Open(sessionID, path, sink)
	if err != nil {
		return nil, fmt.Errorf("open egress channel (Reclaim removes stale sockets): %w", err)
	}
	return ch, nil
}
