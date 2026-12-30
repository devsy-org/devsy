package mcp

import (
	"context"
	"errors"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type setupRunsInput struct {
	Name  string `json:"name,omitempty"`
	After string `json:"after,omitempty"`
	Limit int    `json:"limit,omitempty"`
}

type setupRun struct {
	RunID            string `json:"run_id"`
	WorkspaceAtStart string `json:"workspace_at_start,omitempty"`
	OperationID      string `json:"operation_id,omitempty"`
	CreatedAt        string `json:"created_at"`
	Command          string `json:"command"`
	CommandState     string `json:"command_state"`
	CaptureState     string `json:"capture_state"`
}

type setupRunsOutput struct {
	Runs       []setupRun `json:"runs"`
	HasMore    bool       `json:"has_more"`
	NextCursor string     `json:"next_cursor,omitempty"`
}

func registerSetupRunsTool(s *sdkmcp.Server, g *flags.GlobalFlags) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "workspace_setup_runs",
		Annotations: readOnlyTool(),
		Description: "List retained setup runs in this context, newest first, including removed " +
			"workspaces. Pass 'name' to select a locally saved workspace by identity. " +
			"Use 'limit' (default 20, maximum 100) and pass 'next_cursor' as 'after' for older runs. " +
			"A successful command does not mean every setup hook passed.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in setupRunsInput,
	) (*sdkmcp.CallToolResult, any, error) {
		out, err := handleSetupRuns(ctx, g, in)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return jsonText(out), out, nil
	}))
}

func handleSetupRuns(
	ctx context.Context,
	g *flags.GlobalFlags,
	in setupRunsInput,
) (setupRunsOutput, error) {
	if err := ctx.Err(); err != nil {
		return setupRunsOutput{}, err
	}
	request, err := setupRunSelection(g, in)
	if err != nil {
		return setupRunsOutput{}, err
	}
	store, err := workspacelogs.OpenDefaultForRead()
	if err != nil {
		return setupRunsOutput{}, err
	}
	page, err := store.ListRuns(request)
	if err != nil {
		return setupRunsOutput{}, err
	}
	return summarizeSetupRuns(page), nil
}

func setupRunSelection(
	g *flags.GlobalFlags,
	in setupRunsInput,
) (workspacelogs.IndexRequest, error) {
	pm := config.NewReadOnlyPathManager()
	cfg, err := config.LoadConfigWithPathManager(pm, g.Context, g.Provider)
	if err != nil {
		return workspacelogs.IndexRequest{}, err
	}
	request := workspacelogs.IndexRequest{
		Context: cfg.DefaultContext,
		After:   in.After,
		Limit:   in.Limit,
	}
	if in.Name == "" {
		if g.Owner != "" {
			return request, errors.New("name is required with an owner filter")
		}
		return request, nil
	}
	request.WorkspaceUID, err = savedSetupUID(pm, cfg.DefaultContext, in.Name, g.Owner)
	return request, err
}

func savedSetupUID(
	pm config.PathManager,
	contextName, name string,
	owner platform.OwnerFilter,
) (string, error) {
	id := workspace.ResolveID(name)
	ws, err := provider.LoadWorkspaceConfigWithPathManager(pm, contextName, id)
	if err != nil {
		return "", err
	}
	if ws.ID != id || ws.UID == "" {
		return "", errors.New("workspace has no identity for setup history")
	}
	if ws.IsPlatform() && owner == platform.SelfOwnerFilter {
		return "", errors.New(
			"cannot confirm the platform workspace owner from local setup history",
		)
	}
	return ws.UID, nil
}

func summarizeSetupRuns(page *workspacelogs.IndexResponse) setupRunsOutput {
	out := setupRunsOutput{
		Runs: make([]setupRun, len(page.Runs)), HasMore: page.HasMore, NextCursor: page.NextCursor,
	}
	for i, run := range page.Runs {
		out.Runs[i] = setupRun{
			RunID: run.RunID, WorkspaceAtStart: run.WorkspaceIDAtStart, OperationID: run.TaskID,
			CreatedAt: run.CreatedAt.UTC().Format(time.RFC3339Nano), Command: run.Command,
			CommandState: string(run.CommandState), CaptureState: string(run.CaptureState),
		}
	}
	return out
}
