package mcp

import (
	"context"
	"fmt"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	up "github.com/devsy-org/devsy/cmd/workspace/up"
	"github.com/devsy-org/devsy/internal/core"
	"github.com/devsy-org/devsy/internal/status"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	sdkmcp "github.com/modelcontextprotocol/go-sdk/mcp"
)

type workspaceSummary struct {
	Name     string `json:"name"`
	Provider string `json:"provider,omitempty"`
	IDE      string `json:"ide,omitempty"`
	Source   string `json:"source,omitempty"`
	LastUsed string `json:"last_used,omitempty"`
}

type (
	workspaceListInput  struct{}
	workspaceListOutput struct {
		Workspaces []workspaceSummary `json:"workspaces"`
	}
)

type workspaceStatusInput struct {
	Name string `json:"name" jsonschema:"required"`
}

type workspaceStatusOutput struct {
	*provider.Workspace
	State      string `json:"state,omitempty"`
	StateError string `json:"state_error,omitempty"`
}

const statusQueryTimeout = 30 * time.Second

func registerWorkspaceTools(s *sdkmcp.Server, g *flags.GlobalFlags, sem *opSemaphore) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "workspace_list",
		Annotations: readOnlyTool(),
		Description: "List all Devsy workspaces with their provider, IDE, and source. " +
			"The 'source' field is the canonical workspace-source string and is valid " +
			"input to workspace_create's 'source' argument.",
	}, safeHandler(func(ctx context.Context, _ *sdkmcp.CallToolRequest, _ workspaceListInput,
	) (*sdkmcp.CallToolResult, workspaceListOutput, error) {
		out, err := handleWorkspaceList(ctx, g)
		if err != nil {
			return errorResult(err), workspaceListOutput{}, nil
		}
		return nil, out, nil
	}))

	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "workspace_status",
		Annotations: readOnlyTool(),
		Description: "Get a workspace's saved configuration and live 'state' " +
			"(Running, Stopped, Busy, NotFound, Provisioning or Failed). If the " +
			"state cannot be queried, 'state_error' says why. Use this to check on " +
			"a workspace if a long-running workspace_create call timed out " +
			"client-side (the server-side operation may have continued).",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in workspaceStatusInput,
	) (*sdkmcp.CallToolResult, any, error) {
		out, err := handleWorkspaceStatus(ctx, g, in.Name)
		if err != nil {
			return errorResult(err), nil, nil
		}
		return nil, out, nil
	}))

	registerWorkspaceLifecycleTools(s, g, sem)
}

func handleWorkspaceList(ctx context.Context, g *flags.GlobalFlags) (workspaceListOutput, error) {
	devsyConfig, err := config.LoadConfig(g.Context, g.Provider)
	if err != nil {
		return workspaceListOutput{}, err
	}
	entries, err := core.List(ctx, devsyConfig, core.ListOptions{Owner: g.Owner})
	if err != nil {
		return workspaceListOutput{}, err
	}
	summaries := make([]workspaceSummary, 0, len(entries))
	for _, e := range entries {
		summaries = append(summaries, workspaceSummary{
			Name:     e.ID,
			Provider: e.Provider.Name,
			IDE:      e.IDE.Name,
			Source:   e.Source.String(),
			LastUsed: e.LastUsedTimestamp.Format(time.RFC3339),
		})
	}
	return workspaceListOutput{Workspaces: summaries}, nil
}

func handleWorkspaceStatus(ctx context.Context, g *flags.GlobalFlags, name string) (any, error) {
	if err := requireField("name", name); err != nil {
		return nil, err
	}
	ws, err := getWorkspaceClient(ctx, g, name)
	if err != nil {
		return nil, err
	}
	out := workspaceStatusOutput{Workspace: ws.WorkspaceConfig()}
	queryCtx, cancel := context.WithTimeout(ctx, statusQueryTimeout)
	defer cancel()
	current, err := core.Status(queryCtx, ws, core.StatusOptions{
		ContainerStatus: true,
	})
	if err != nil {
		out.StateError = ClassifyError(err).Message
		return out, nil
	}
	out.State = current.State
	return out, nil
}

// getWorkspaceClient loads the devsy config and resolves an existing workspace by name.
func getWorkspaceClient(
	ctx context.Context, g *flags.GlobalFlags, name string,
) (client2.BaseWorkspaceClient, error) {
	devsyConfig, err := config.LoadConfig(g.Context, g.Provider)
	if err != nil {
		return nil, err
	}
	return core.Open(ctx, devsyConfig, name, g.Owner)
}

// errorResult builds an isError CallToolResult carrying the classified payload.
// The raw error is logged so operators can see the unclassified failure detail.
func errorResult(err error) *sdkmcp.CallToolResult {
	log.Errorf("mcp tool error: %v", err)
	payload := ClassifyError(err)
	return &sdkmcp.CallToolResult{
		IsError:           true,
		Content:           []sdkmcp.Content{&sdkmcp.TextContent{Text: payload.Message}},
		StructuredContent: payload,
	}
}

type nameInput struct {
	Name  string `json:"name"            jsonschema:"required"`
	Force bool   `json:"force,omitempty"`
}

type opOK struct {
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

type createInput struct {
	Source           string `json:"source"                      jsonschema:"required"`
	Name             string `json:"name,omitempty"`
	Provider         string `json:"provider,omitempty"`
	IDE              string `json:"ide,omitempty"`
	DevcontainerPath string `json:"devcontainer_path,omitempty"`
	MachineProfile   string `json:"machine_profile,omitempty"`
	ExpiresAfter     string `json:"expires_after,omitempty"`
	OnExpiry         string `json:"on_expiry,omitempty"`
	Background       bool   `json:"background,omitempty"`
}

type startInput struct {
	Name       string `json:"name"                 jsonschema:"required"`
	Force      bool   `json:"force,omitempty"`
	Background bool   `json:"background,omitempty"`
}

func registerWorkspaceLifecycleTools(s *sdkmcp.Server, g *flags.GlobalFlags, sem *opSemaphore) {
	registerWorkspaceStartTool(s, g, sem)
	registerWorkspaceStopTool(s, g)
	registerWorkspaceDeleteTool(s, g)
	registerWorkspaceCreateTool(s, g, sem)
}

func registerWorkspaceStartTool(s *sdkmcp.Server, g *flags.GlobalFlags, sem *opSemaphore) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "workspace_start",
		Annotations: changingTool(true),
		Description: "Start (or resume) an existing workspace by name. The name must " +
			"match a workspace from workspace_list; use workspace_create to make a new one. " +
			"May take a minute or more while the container starts. Set background=true " +
			"to get a operation_id back at once and poll operation_status.",
	}, safeHandler(func(
		ctx context.Context, req *sdkmcp.CallToolRequest, in startInput,
	) (*sdkmcp.CallToolResult, any, error) {
		if err := requireField("name", in.Name); err != nil {
			return errorResult(err), nil, nil
		}
		release, err := sem.acquire(ctx)
		if err != nil {
			return errorResult(err), nil, nil
		}
		defer release()
		if in.Background {
			out, err := startWorkspaceInBackground(ctx, g, in.Name)
			if err != nil {
				return errorResult(err), nil, nil
			}
			return nil, out, nil
		}
		err = streamLogsToSession(ctx, req.Session, func() error {
			return startWorkspace(ctx, g, in.Name)
		})
		if err != nil {
			return errorResult(err), nil, nil
		}
		return nil, opOK{OK: true}, nil
	}))
}

func registerWorkspaceStopTool(s *sdkmcp.Server, g *flags.GlobalFlags) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "workspace_stop",
		Annotations: changingTool(false),
		Description: "Stop a running workspace by name. The name must match a workspace from workspace_list.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in nameInput,
	) (*sdkmcp.CallToolResult, opOK, error) {
		if err := requireField("name", in.Name); err != nil {
			return errorResult(err), opOK{}, nil
		}
		return opResultHandler(func() error { return stopWorkspace(ctx, g, in.Name) })
	}))
}

func registerWorkspaceDeleteTool(s *sdkmcp.Server, g *flags.GlobalFlags) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "workspace_delete",
		Annotations: changingTool(true),
		Description: "Delete a workspace by name (must match workspace_list). " +
			"Pass force=true to force-delete even if the remote state is missing.",
	}, safeHandler(func(
		ctx context.Context, _ *sdkmcp.CallToolRequest, in nameInput,
	) (*sdkmcp.CallToolResult, opOK, error) {
		if err := requireField("name", in.Name); err != nil {
			return errorResult(err), opOK{}, nil
		}
		return opResultHandler(func() error { return deleteWorkspace(ctx, g, in.Name, in.Force) })
	}))
}

func registerWorkspaceCreateTool(s *sdkmcp.Server, g *flags.GlobalFlags, sem *opSemaphore) {
	sdkmcp.AddTool(s, &sdkmcp.Tool{
		Name:        "workspace_create",
		Annotations: changingTool(true),
		Description: "Create and start a new workspace. May take several minutes on " +
			"first use (image pull, git clone, post-create commands); if the call " +
			"times out client-side, the server-side operation likely continued - " +
			"poll workspace_status to check. Prefer background=true for anything " +
			"that builds or pulls: it returns a operation_id at once; poll operation_status " +
			"and read operation_logs.\n" +
			"\n" +
			"source: a git URL (https://, git@host:repo, ssh://, or git:https://... " +
			"as emitted by workspace_list), an absolute local path, or a container " +
			"image reference.\n" +
			"provider: the name of a configured provider; see provider_list. " +
			"Defaults to the active context's default provider.\n" +
			"machine_profile: a named machine size from provider_profiles. It only " +
			"applies when the workspace is new.\n" +
			"expires_after: a duration such as 8h after which the workspace expires. " +
			"on_expiry is 'stop' (default) or 'delete'. 'delete' permanently destroys " +
			"the workspace, including work that was not pushed, so set it only when " +
			"the user asked for that.",
	}, safeHandler(func(
		ctx context.Context, req *sdkmcp.CallToolRequest, in createInput,
	) (*sdkmcp.CallToolResult, any, error) {
		if err := requireField("source", in.Source); err != nil {
			return errorResult(err), nil, nil
		}
		release, err := sem.acquire(ctx)
		if err != nil {
			return errorResult(err), nil, nil
		}
		defer release()

		if in.Background {
			out, err := submitDetachedUp(ctx, g, in)
			if err != nil {
				return errorResult(err), nil, nil
			}
			return nil, out, nil
		}

		var out any
		streamErr := streamLogsToSession(ctx, req.Session, func() error {
			out, err = createWorkspace(ctx, g, in)
			return err
		})
		if streamErr != nil {
			return errorResult(streamErr), nil, nil
		}
		return nil, out, nil
	}))
}

func startWorkspace(ctx context.Context, g *flags.GlobalFlags, name string) error {
	// RunFromOptions creates the workspace if the name doesn't resolve;
	// pre-check existence to keep workspace_start lookup-only. A TOCTOU race
	// with a concurrent delete surfaces as an actionable error.
	if _, err := getWorkspaceClient(ctx, g, name); err != nil {
		return err
	}
	return runUp(ctx, g, createInput{Source: name})
}

func startWorkspaceInBackground(
	ctx context.Context, g *flags.GlobalFlags, name string,
) (taskSubmitted, error) {
	if _, err := getWorkspaceClient(ctx, g, name); err != nil {
		return taskSubmitted{}, err
	}
	return submitDetachedUp(ctx, g, createInput{Source: name})
}

func stopWorkspace(ctx context.Context, g *flags.GlobalFlags, name string) error {
	devsyConfig, err := config.LoadConfig(g.Context, g.Provider)
	if err != nil {
		return err
	}
	workspaceClient, err := core.Open(ctx, devsyConfig, name, g.Owner)
	if err != nil {
		return err
	}
	return core.Stop(ctx, core.StopRequest{
		Config:   devsyConfig,
		Client:   workspaceClient,
		Reporter: status.NewLogReporter(),
		Owner:    g.Owner,
	})
}

func deleteWorkspace(ctx context.Context, g *flags.GlobalFlags, name string, force bool) error {
	devsyConfig, err := config.LoadConfig(g.Context, g.Provider)
	if err != nil {
		return err
	}
	return core.Delete(ctx, core.DeleteRequest{
		Config:   devsyConfig,
		Name:     name,
		Reporter: status.NewLogReporter(),
		DeleteOptions: core.DeleteOptions{
			DeleteOptions: client2.DeleteOptions{Force: force},
			Owner:         g.Owner,
		},
	})
}

func createWorkspace(ctx context.Context, g *flags.GlobalFlags, in createInput) (any, error) {
	if err := runUp(ctx, g, in); err != nil {
		return nil, err
	}
	lookup := in.Name
	if lookup == "" {
		lookup = in.Source
	}
	ws, err := getWorkspaceClient(ctx, g, lookup)
	if err != nil {
		return nil, err
	}
	return ws.WorkspaceConfig(), nil
}

func parseExpiresAfter(value string) (time.Duration, error) {
	if value == "" {
		return 0, nil
	}
	after, err := time.ParseDuration(value)
	if err != nil || after <= 0 {
		return 0, fmt.Errorf("invalid expires_after %q, use a duration such as 8h", value)
	}
	return after, nil
}

func runUp(ctx context.Context, g *flags.GlobalFlags, in createInput) error {
	expiresAfter, err := parseExpiresAfter(in.ExpiresAfter)
	if err != nil {
		return err
	}
	return up.RunFromOptions(ctx, g, up.Options{
		MachineProfile:   in.MachineProfile,
		ExpiresAfter:     expiresAfter,
		OnExpiry:         in.OnExpiry,
		Source:           in.Source,
		Name:             in.Name,
		Provider:         in.Provider,
		IDE:              in.IDE,
		DevcontainerPath: in.DevcontainerPath,
		RequireTrust:     true,
	})
}
