package connector

import (
	"context"
	"fmt"
	"sync"

	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/tunnel"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

// openMachine connects to a machine-provider workspace. The workspace
// operation lock covers the UID recheck and the start-existing step and is
// released as soon as the final connection is ready.
func (c *Connector) openMachine(
	ctx context.Context,
	cfg *config.Config,
	wc client.WorkspaceClient,
	g gateway.Grant,
) (*gateway.BackendConn, error) {
	if err := wc.Lock(ctx); err != nil {
		return nil, fmt.Errorf("lock workspace: %w", err)
	}
	unlock := sync.OnceFunc(wc.Unlock)
	defer unlock()
	if err := recheckUID(wc, g.Context, g.WorkspaceUID); err != nil {
		return nil, err
	}
	if err := clientimplementation.StartExistingWait(ctx, wc); err != nil {
		return nil, err
	}
	spec := newFinalSpec(wc, g, unlock)

	return c.chain(ctx, func(rctx context.Context, h tunnel.Handler) error {
		return tunnel.NewContainerTunnel(wc).RequireExisting().Run(rctx, h, cfg, nil)
	}, spec)
}

// recheckUID reads the record again under the lock, so a delete and recreate
// that raced the first lookup is caught before any provider work.
func recheckUID(wc client.WorkspaceClient, contextName, workspaceUID string) error {
	ws := wc.WorkspaceConfig()
	if ws == nil {
		return ErrWorkspaceChanged
	}
	current, err := provider.LoadWorkspaceConfig(contextName, ws.ID)
	if err != nil || current.UID != workspaceUID {
		return ErrWorkspaceChanged
	}

	return nil
}
