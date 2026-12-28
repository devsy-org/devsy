package core

import (
	"context"

	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/internal/workspacejournal"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
)

func Open(
	ctx context.Context,
	devsyConfig *config.Config,
	name string,
	owner platform.OwnerFilter,
) (client.BaseWorkspaceClient, error) {
	return workspace.Get(ctx, workspace.GetOptions{
		DevsyConfig: devsyConfig,
		Args:        []string{name},
		Owner:       owner,
	})
}

type StatusOptions struct {
	client.StatusOptions
	Recovery bool
}

func Status(
	ctx context.Context,
	workspaceClient client.BaseWorkspaceClient,
	opts StatusOptions,
) (client.WorkspaceStatus, error) {
	state, err := workspaceClient.Status(ctx, opts.StatusOptions)
	if err != nil {
		return client.WorkspaceStatus{}, err
	}
	return client.WorkspaceStatus{
		ID:            workspaceClient.Workspace(),
		Context:       workspaceClient.Context(),
		Provider:      workspaceClient.Provider(),
		State:         string(state),
		Recovery:      opts.Recovery && recovery(workspaceClient, state),
		LastOperation: lastOperation(workspaceClient.Workspace()),
	}, nil
}

func recovery(workspaceClient client.BaseWorkspaceClient, state client.Status) bool {
	if state != client.StatusRunning {
		return false
	}
	result, err := provider.LoadWorkspaceResult(
		workspaceClient.Context(), workspaceClient.Workspace(),
	)
	return err == nil && result != nil && result.RecoveryContainer
}

func lastOperation(workspaceID string) *client.OperationSummary {
	dir, err := workspacejournal.DefaultDir()
	if err != nil {
		return nil
	}
	event, err := workspacejournal.Last(dir, workspaceID)
	if err != nil || event == nil {
		return nil
	}
	return operationSummary(event)
}

func Operations(events []workspacejournal.Event) map[string]*client.OperationSummary {
	latest := map[string]workspacejournal.Event{}
	for _, event := range events {
		latest[event.WorkspaceID] = event
	}
	summaries := make(map[string]*client.OperationSummary, len(latest))
	for id, event := range latest {
		summaries[id] = operationSummary(&event)
	}
	return summaries
}

func operationSummary(event *workspacejournal.Event) *client.OperationSummary {
	summary := &client.OperationSummary{
		Timestamp:      event.Timestamp,
		Pipeline:       string(event.Pipeline),
		Phase:          string(event.Phase),
		State:          string(event.State),
		DurationMillis: event.DurationMillis,
	}
	if event.Error != nil {
		summary.Error = &client.ErrorInfo{
			Code:    event.Error.Code,
			Message: event.Error.Message,
			Hint:    event.Error.Hint,
			Context: event.Error.Context,
		}
	}
	return summary
}
