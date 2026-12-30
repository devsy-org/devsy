package mcp

import (
	"context"

	cliconfig "github.com/devsy-org/devsy/cmd/config"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type startupInput struct {
	Folder string `json:"workspace_folder" jsonschema:"required"`
	Config string `json:"config,omitempty"`
}

func registerStartupPlan(s *sdkmcp.Server) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "workspace_startup_plan",
		Annotations: readOnlyTool(),
		Description: "Preview declared dev container startup for a local workspace_folder. " +
			"Use config to select a relative file. Returns resource and access requests, " +
			"host and container hooks and the waitFor boundary without command text or mount paths. " +
			"Does not run commands, resolve remote parents or inspect features or images.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in startupInput,
	) (*sdkmcp.CallToolResult, cliconfig.StartupPlan, error) {
		if err := ctx.Err(); err != nil {
			return nil, cliconfig.StartupPlan{}, err
		}
		plan, err := cliconfig.PlanStartup(in.Folder, in.Config)
		if err != nil {
			return errorResult(err), cliconfig.StartupPlan{}, nil
		}
		return nil, plan, nil
	}))
}
