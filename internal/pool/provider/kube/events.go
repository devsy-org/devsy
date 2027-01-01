package kube

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/egress/relay"
	"github.com/devsy-org/devsy/internal/pool/provider"
)

func (p *Provider) socketPath(id string) string {
	sum := sha256.Sum256([]byte(id))
	return filepath.Join(p.cfg.StateDir, "ev", hex.EncodeToString(sum[:8])+".sock")
}

func (p *Provider) OpenEventsChannel(
	hub *channel.Hub, pool, id string, sink channel.Sink,
) (*channel.Channel, error) {
	if err := checkSession(context.Background(), pool, id); err != nil {
		return nil, err
	}
	path := p.socketPath(id)
	if err := channel.CheckSocketPathLength(path); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	return hub.Open(id, path, sink)
}

func (p *Provider) relayDialer(pod string) relay.Dialer {
	return func(ctx context.Context, in io.Reader, out io.Writer) error {
		_, err := p.cfg.Transport.Stream(ctx, pod, []string{
			binary, "internal", relay.CommandName, "--socket", eventsSocket,
		}, Streams{In: in, Out: out, Err: io.Discard})
		return err
	}
}

var _ interface {
	provider.Provider
	OpenEventsChannel(*channel.Hub, string, string, channel.Sink) (*channel.Channel, error)
} = (*Provider)(nil)
