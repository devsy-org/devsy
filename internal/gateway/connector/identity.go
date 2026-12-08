package connector

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	devssh "github.com/devsy-org/devsy/pkg/ssh"
	"github.com/devsy-org/devsy/pkg/transport"
	"github.com/devsy-org/devsy/pkg/tunnel"
	"github.com/devsy-org/devsy/pkg/workspace"
	"golang.org/x/crypto/ssh"
)

// VerifyIdentity checks, at grant time, that user exists in the workspace's
// container and resolves to a non-root UID and GID. It starts an existing
// stopped workspace like a connection would, and never creates one.
func (c *Connector) VerifyIdentity(
	ctx context.Context,
	contextName, workspaceUID, user string,
) (gateway.Identity, error) {
	if err := gateway.ValidAccount(user); err != nil {
		return gateway.Identity{}, err
	}
	cfg, err := c.loadConfig(contextName)
	if err != nil {
		return gateway.Identity{}, fmt.Errorf("load context %q: %w", contextName, err)
	}
	cl, err := c.loadClient(cfg, workspaceUID)
	if err != nil {
		return gateway.Identity{}, err
	}
	var id gateway.Identity
	probe := func(ctx context.Context, intermediate *ssh.Client) error {
		var perr error
		id, perr = probeAccount(ctx, intermediate, user, tunnel.ResolveAgentConfig(cl))

		return perr
	}
	target := probeTarget{
		cfg: cfg, contextName: contextName, workspaceUID: workspaceUID, probe: probe,
	}
	if err := runProbe(ctx, cl, target); err != nil {
		return gateway.Identity{}, err
	}

	return id, nil
}

// probeTarget carries what a probe needs besides the client.
type probeTarget struct {
	cfg          *config.Config
	contextName  string
	workspaceUID string
	probe        tunnel.Handler
}

func runProbe(ctx context.Context, cl client.BaseWorkspaceClient, t probeTarget) error {
	switch typed := cl.(type) {
	case client.WorkspaceClient:
		return probeMachine(ctx, typed, t)
	case client.ProxyClient:
		return probeProxy(ctx, typed, t.probe)
	default:
		return ErrUnsupported
	}
}

func probeMachine(ctx context.Context, wc client.WorkspaceClient, t probeTarget) error {
	if err := wc.Lock(ctx); err != nil {
		return fmt.Errorf("lock workspace: %w", err)
	}
	unlock := sync.OnceFunc(wc.Unlock)
	defer unlock()
	if err := recheckUID(wc, t.contextName, t.workspaceUID); err != nil {
		return err
	}
	if err := clientimplementation.StartExistingWait(ctx, wc); err != nil {
		return err
	}
	// The probe handler returns as soon as it has its answer, which ends the
	// tunnel; the operation lock is held until then.
	return tunnel.NewContainerTunnel(wc).RequireExisting().Run(ctx, t.probe, t.cfg, nil)
}

func probeProxy(ctx context.Context, pc client.ProxyClient, probe tunnel.Handler) error {
	conn, err := pc.OpenSSHTransport(ctx, client.SSHTransportOptions{})
	if err != nil {
		return err
	}

	return transport.RunManaged(transport.RunManagedOptions{
		Parent:        ctx,
		Conn:          conn,
		TransportSide: transport.SideProvider,
		Metadata:      transport.LogMetadata{Mode: "gateway-probe", TransportImpl: "callback"},
		Handler: func(hctx context.Context) error {
			intermediate, err := devssh.ClientFromManagedConn(
				hctx,
				conn,
				devssh.ManagedClientOptions{},
			)
			if err != nil {
				return err
			}
			defer func() { _ = intermediate.Close() }()

			return probe(hctx, intermediate)
		},
	})
}

// probeAccount asks the container for the account's IDs with structured
// arguments, never by interpolating the name into a shell string.
func probeAccount(
	ctx context.Context,
	intermediate *ssh.Client,
	user string,
	agent provider.ProviderAgentConfig,
) (gateway.Identity, error) {
	if agent.RunsFixedNonRootUser() {
		return probeFixedAccount(ctx, intermediate, user)
	}
	uid, err := idValue(ctx, intermediate, "-u", user)
	if err != nil {
		return gateway.Identity{}, err
	}
	gid, err := idValue(ctx, intermediate, "-g", user)
	if err != nil {
		return gateway.Identity{}, err
	}

	return checkNonRoot(user, uid, gid)
}

// probeFixedAccount handles a runtime that always runs as one non-root user:
// the requested name must be that user.
func probeFixedAccount(
	ctx context.Context,
	intermediate *ssh.Client,
	user string,
) (gateway.Identity, error) {
	name, err := runID(ctx, intermediate, []string{"id", "-un"})
	if err != nil {
		return gateway.Identity{}, err
	}
	if name != user {
		return gateway.Identity{}, fmt.Errorf(
			"%w: the runtime always runs as %q", ErrIdentityMismatch, name)
	}
	uid, err := idValue(ctx, intermediate, "-u", "")
	if err != nil {
		return gateway.Identity{}, err
	}
	gid, err := idValue(ctx, intermediate, "-g", "")
	if err != nil {
		return gateway.Identity{}, err
	}

	return checkNonRoot(user, uid, gid)
}

func idValue(ctx context.Context, intermediate *ssh.Client, flag, user string) (int, error) {
	args := []string{"id", flag}
	if user != "" {
		args = append(args, "--", user)
	}
	out, err := runID(ctx, intermediate, args)
	if err != nil {
		return 0, fmt.Errorf("the container user %q does not exist: %w", user, err)
	}
	n, err := strconv.Atoi(out)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("unexpected id output %q", out)
	}

	return n, nil
}

func runID(ctx context.Context, intermediate *ssh.Client, args []string) (string, error) {
	var stdout, stderr bytes.Buffer
	err := devssh.Run(ctx, devssh.RunOptions{
		Client:  intermediate,
		Command: shellescape.QuoteCommand(args),
		Stdout:  &stdout,
		Stderr:  &stderr,
	})
	if err != nil {
		return "", errors.New(strings.TrimSpace(stderr.String()))
	}

	return strings.TrimSpace(stdout.String()), nil
}

func checkNonRoot(user string, uid, gid int) (gateway.Identity, error) {
	if uid == 0 || gid == 0 {
		return gateway.Identity{}, fmt.Errorf(
			"container user %q resolves to root (uid %d, gid %d): %w",
			user,
			uid,
			gid,
			ErrUnsafeIdentity,
		)
	}

	return gateway.Identity{User: user, UID: uid, GID: gid}, nil
}

// DefaultUser returns the workspace's configured non-root user, or "" when
// none is set or it is root, in which case the caller must name one.
func DefaultUser(contextName, workspaceID string) string {
	result, err := provider.LoadWorkspaceResult(contextName, workspaceID)
	if err != nil || result == nil || result.MergedConfig == nil {
		return ""
	}
	for _, name := range []string{result.MergedConfig.RemoteUser, result.MergedConfig.ContainerUser} {
		if name != "" && name != "root" {
			return name
		}
	}

	return ""
}

// WorkspaceResolver reports workspaces by UID for the worker's reconcile
// loop. It reads local records only.
type WorkspaceResolver struct{}

// Lookup implements gateway.Resolver.
func (WorkspaceResolver) Lookup(
	_ context.Context,
	contextName, uid string,
) (gateway.WorkspaceInfo, error) {
	ws, err := workspace.FindByUID(contextName, uid)
	if errors.Is(err, workspace.ErrUIDNotFound) || errors.Is(err, workspace.ErrPlatformManaged) {
		return gateway.WorkspaceInfo{}, gateway.ErrWorkspaceGone
	}
	if err != nil {
		return gateway.WorkspaceInfo{}, err
	}

	return gateway.WorkspaceInfo{ID: ws.ID}, nil
}
