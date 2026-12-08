package workspace

import (
	"context"

	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/gateway"
	"github.com/devsy-org/devsy/pkg/log"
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

// revokeGatewayAccessByUID is the shared revoke step for every delete path,
// including the forced folder removal that has no workspace client.
func revokeGatewayAccessByUID(ctx context.Context, contextName, uid, workspaceID string) {
	if uid == "" {
		return
	}
	if err := gateway.RevokeForWorkspace(ctx, contextName, uid); err != nil {
		log.Warnf("could not revoke remote access for workspace %s: %v", workspaceID, err)
	}
}
