package core

import (
	"context"
	"slices"

	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
)

type ListOptions struct {
	SkipPlatform bool
	Owner        platform.OwnerFilter
}

func List(
	ctx context.Context,
	devsyConfig *config.Config,
	opts ListOptions,
) ([]*provider.Workspace, error) {
	workspaces, err := workspace.List(ctx, devsyConfig, opts.SkipPlatform, opts.Owner)
	if err != nil {
		return nil, err
	}
	sortByLastUsed(workspaces)
	return workspaces, nil
}

func ListLocal(contextName string) ([]*provider.WorkspaceListEntry, error) {
	workspaces, err := workspace.ListLocalWorkspaces(contextName, true)
	if err != nil {
		return nil, err
	}
	sortByLastUsed(workspaces)
	return provider.NewWorkspaceListEntries(workspaces), nil
}

func sortByLastUsed(workspaces []*provider.Workspace) {
	slices.SortStableFunc(workspaces, func(a, b *provider.Workspace) int {
		return b.LastUsedTimestamp.Compare(a.LastUsedTimestamp.Time)
	})
}
