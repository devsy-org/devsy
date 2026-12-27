// Package connector opens the final per-user SSH connection of one workspace
// for the gateway. It reuses the existing provider transports but starts no
// credential services, and it only starts workspaces that already exist.
package connector

import (
	"context"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/internal/tunnel"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/workspace"
)

// Errors a connection attempt can end with.
var (
	ErrUnsafeIdentity    = errors.New("the grant does not carry a verified non-root account")
	ErrUnsupported       = errors.New("this workspace type cannot be shared through the gateway")
	ErrWorkspaceChanged  = errors.New("the workspace changed since the grant was created")
	ErrAgentTooOld       = errors.New("the workspace agent is too old to verify the account")
	ErrIdentityMismatch  = errors.New("the workspace account does not match the grant")
	errClosedBeforeReady = errors.New("the backend closed before it was ready")
)

// Connector implements gateway.Backend over the real workspace clients.
type Connector struct {
	loadConfig func(contextName string) (*config.Config, error)
	loadClient func(cfg *config.Config, uid string) (client.BaseWorkspaceClient, error)
	chain      func(ctx context.Context, run runner, spec finalSpec) (*gateway.BackendConn, error)
}

// New returns a Connector that reads local workspace records.
func New() *Connector {
	return &Connector{
		loadConfig: func(contextName string) (*config.Config, error) {
			return config.LoadConfig(contextName, "")
		},
		loadClient: workspace.LoadClientByUID,
		chain:      openChain,
	}
}

// Open implements gateway.Backend. It returns the *ssh.Client of the final
// per-user server, owned by the BackendConn, whose Close releases every layer.
func (c *Connector) Open(ctx context.Context, d gateway.Decision) (*gateway.BackendConn, error) {
	if err := checkGrantIdentity(d.Grant); err != nil {
		return nil, err
	}
	cfg, err := c.loadConfig(d.Grant.Context)
	if err != nil {
		return nil, fmt.Errorf("load context %q: %w", d.Grant.Context, err)
	}
	cl, err := c.loadClient(cfg, d.Grant.WorkspaceUID)
	if err != nil {
		return nil, err
	}
	if err := checkLoaded(cl, d.Grant); err != nil {
		return nil, err
	}

	switch typed := cl.(type) {
	case client.WorkspaceClient:
		return c.openMachine(ctx, cfg, typed, d.Grant)
	case client.ProxyClient:
		return c.openProxy(ctx, typed, d.Grant)
	default:
		return nil, ErrUnsupported
	}
}

// checkGrantIdentity refuses a grant that is not a verified non-root account,
// whatever the policy file says.
func checkGrantIdentity(g gateway.Grant) error {
	if g.UID <= 0 || g.GID <= 0 || g.RunAsUser == "" || g.RunAsUser == "root" {
		return ErrUnsafeIdentity
	}

	return nil
}

func checkLoaded(cl client.BaseWorkspaceClient, g gateway.Grant) error {
	ws := cl.WorkspaceConfig()
	if ws == nil || ws.UID != g.WorkspaceUID || ws.Context != g.Context {
		return ErrWorkspaceChanged
	}
	if ws.IsPlatform() {
		return workspace.ErrPlatformManaged
	}

	return nil
}

// finalSpec describes the final server to launch and what to do once it is up.
type finalSpec struct {
	command tunnel.ServerCommandOptions
	user    string
	onReady func()
}

func newFinalSpec(cl client.BaseWorkspaceClient, g gateway.Grant, onReady func()) finalSpec {
	return finalSpec{
		command: tunnel.ServerCommandOptions{
			Agent:   tunnel.ResolveAgentConfig(cl),
			Workdir: tunnel.ResolveWorkdir("", cl),
			User:    g.RunAsUser,
			Require: &tunnel.RequiredIdentity{UID: g.UID, GID: g.GID},
		},
		user:    g.RunAsUser,
		onReady: onReady,
	}
}
