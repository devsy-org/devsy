package connector

import (
	"context"

	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/transport"
	"github.com/devsy-org/devsy/internal/tunnel"
	"github.com/devsy-org/devsy/pkg/client"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
)

// openProxy connects through a proxy provider's SSH transport. That contract
// has no start-existing operation, so a stopped workspace is the provider's
// to report; the gateway never falls back to a generic up.
func (c *Connector) openProxy(
	ctx context.Context,
	pc client.ProxyClient,
	g gateway.Grant,
) (*gateway.BackendConn, error) {
	if err := checkLoaded(pc, g); err != nil {
		return nil, err
	}
	spec := newFinalSpec(pc, g, nil)

	return c.chain(ctx, func(rctx context.Context, h tunnel.Handler) error {
		return runProxy(rctx, pc, g, h)
	}, spec)
}

func runProxy(
	ctx context.Context,
	pc client.ProxyClient,
	g gateway.Grant,
	h tunnel.Handler,
) error {
	conn, err := pc.OpenSSHTransport(ctx, client.SSHTransportOptions{User: g.RunAsUser})
	if err != nil {
		return err
	}

	return transport.RunManaged(transport.RunManagedOptions{
		Parent:        ctx,
		Conn:          conn,
		TransportSide: transport.SideProvider,
		Metadata: transport.LogMetadata{
			Provider: pc.Provider(), Mode: "gateway-proxy",
			Workspace: pc.Workspace(), TransportImpl: "callback",
		},
		Handler: func(hctx context.Context) error {
			intermediate, err := devssh.ClientFromManagedConn(
				hctx, conn, devssh.ManagedClientOptions{User: g.RunAsUser},
			)
			if err != nil {
				return err
			}
			defer func() { _ = intermediate.Close() }()

			return h(hctx, intermediate)
		},
	})
}
