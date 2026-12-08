package workspace

import (
	"context"
	"errors"
	"io/fs"
	"os"

	"github.com/devsy-org/devsy/internal/gateway"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/log"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
)

// revokeGatewayAccess drops the remote access grants of a deleted workspace,
// matched by UID. The gateway also fails closed on every lookup and reconciles
// on an interval, so a failure here only delays revocation.
func revokeGatewayAccess(ctx context.Context, c client.BaseWorkspaceClient) {
	ws := c.WorkspaceConfig()
	if ws == nil {
		return
	}
	revokeGatewayAccessByUID(ctx, ws.Context, ws.UID, ws.ID)
}

// revokeIfRecordRemoved revokes after a failed delete when the workspace record
// is already gone, so the failure cannot leave grants that a re-import of the
// same export would match again.
func revokeIfRecordRemoved(ctx context.Context, c client.BaseWorkspaceClient) {
	ws := c.WorkspaceConfig()
	if ws == nil || !recordRemoved(ws.Context, ws.ID) {
		return
	}
	revokeGatewayAccess(ctx, c)
}

// recordRemoved reports whether the workspace directory no longer exists.
func recordRemoved(contextName, workspaceID string) bool {
	dir, err := providerpkg.GetWorkspaceDir(contextName, workspaceID)
	if err != nil {
		return false
	}
	_, err = os.Stat(dir)

	return errors.Is(err, fs.ErrNotExist)
}

// Seams for tests; they are the gateway's own revoke hooks.
var (
	revokeByUID = gateway.RevokeForWorkspace
	revokeGone  = func(ctx context.Context, contextName string) error {
		return gateway.RevokeGoneForContext(ctx, UIDResolver{}, contextName)
	}
)

// revokeGatewayAccessByUID is the shared revoke step for every delete path,
// including the forced folder removal that has no workspace client. A record
// that could not be read leaves no UID, and the workspace ID stored in a grant
// may be stale after a rename, so every grant UID in the context is checked
// against the records and the ones reported gone are revoked. The revoke ignores cancellation of the caller: an
// interrupted delete must still reach the worker, and the hook has its own
// timeout.
func revokeGatewayAccessByUID(ctx context.Context, contextName, uid, workspaceID string) {
	ctx = context.WithoutCancel(ctx)
	var err error
	switch {
	case uid != "":
		err = revokeByUID(ctx, contextName, uid)
	case workspaceID != "":
		err = revokeGone(ctx, contextName)
	default:
		return
	}
	if err != nil {
		log.Warnf("could not revoke remote access for workspace %s: %v", workspaceID, err)
	}
}
