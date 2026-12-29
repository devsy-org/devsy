package workspace

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
)

func (cmd *LogsCmd) resolveTarget(cfg *config.Config, args []string) (setupTarget, error) {
	target := setupTarget{context: cfg.DefaultContext}
	if len(args) == 0 {
		if cmd.Owner != "" {
			return target, errors.New("a workspace is required with an owner filter")
		}
		return target, nil
	}
	target.named, target.workspaceID = true, workspace.ResolveID(args[0])
	ws, err := provider.LoadWorkspaceConfig(target.context, target.workspaceID)
	if err != nil {
		return target, cmd.missingSetupWorkspace(err)
	}
	if ws.IsPlatform() && cmd.Owner == platform.SelfOwnerFilter {
		return target, errors.New(
			"cannot confirm the platform workspace owner from local setup history",
		)
	}
	if ws.ID != target.workspaceID || ws.UID == "" {
		return target, errors.New("workspace has no identity for setup history")
	}
	target.uid, target.cfg = ws.UID, cfg
	return target, nil
}

func (cmd *LogsCmd) missingSetupWorkspace(err error) error {
	if errors.Is(err, os.ErrNotExist) && cmd.RunID != "" && cmd.RunID != runLatest &&
		cmd.Owner == "" {
		return nil
	}
	return fmt.Errorf("get workspace for setup logs: %w", err)
}

func newRefresher(t setupTarget) refresher {
	if !t.named {
		return noRefresher{reason: reasonNoWorkspace}
	}
	if t.cfg == nil {
		return noRefresher{reason: workspacelogs.ReasonRefreshUnsupported}
	}
	return &savedWorkspaceRefresh{target: t}
}

type savedWorkspaceRefresh struct {
	target setupTarget
	source refresher
}

func (r *savedWorkspaceRefresh) refresh(
	ctx context.Context,
	store *workspacelogs.Store,
	runID string,
) string {
	if r.source == nil {
		r.source = r.target.openRefreshSource()
	}
	return r.source.refresh(ctx, store, runID)
}

func (t setupTarget) openRefreshSource() refresher {
	unavailable := noRefresher{reason: workspacelogs.ReasonRefreshUnsupported}
	base, err := workspace.OpenLocal(t.cfg, t.workspaceID)
	if err != nil {
		return unavailable
	}
	ws, ok := base.(client.WorkspaceClient)
	if !ok || ws.WorkspaceConfig() == nil || ws.WorkspaceConfig().UID != t.uid {
		return unavailable
	}
	return &agentRefresher{client: ws, context: t.context, uid: t.uid}
}
