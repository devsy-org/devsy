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
	if ws == nil || ws.UID == "" {
		return
	}
	if err := gateway.RevokeForWorkspace(ctx, ws.Context, ws.UID); err != nil {
		log.Warnf("could not revoke remote access for workspace %s: %v", ws.ID, err)
	}
}
