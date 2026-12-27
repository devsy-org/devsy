package core

import (
	"context"

	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/workspace"
)

type DeleteOptions struct {
	client.DeleteOptions
	Owner platform.OwnerFilter
}

type DeleteTarget struct {
	Client client.BaseWorkspaceClient
	Args   []string
}

func DeleteWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	target DeleteTarget,
	opts DeleteOptions,
) (string, error) {
	return workspace.Delete(ctx, workspace.DeleteOptions{
		DevsyConfig:    devsyConfig,
		Client:         target.Client,
		Args:           target.Args,
		IgnoreNotFound: opts.IgnoreNotFound,
		Force:          opts.Force,
		ClientDelete:   opts.DeleteOptions,
		Owner:          opts.Owner,
	})
}

type DeleteRequest struct {
	Config   *config.Config
	Name     string
	Reporter status.Reporter
	DeleteOptions
}

func Delete(ctx context.Context, request DeleteRequest) error {
	target := DeleteTarget{Args: []string{request.Name}}
	workspaceID := request.Name
	workspaceClient, err := Open(ctx, request.Config, request.Name, request.Owner)
	if err != nil {
		log.Debugf("resolve workspace %q before delete: %v", request.Name, err)
	} else {
		target.Client = workspaceClient
		workspaceID = workspaceClient.Workspace()
	}

	reporter := Journal(request.Reporter, workspaceID)
	return status.Run(
		ctx,
		reporter,
		status.Operation{Phase: status.PhaseDeletingWorkspace},
		func(ctx context.Context) error {
			_, err := DeleteWorkspace(
				status.WithReporter(ctx, reporter),
				request.Config, target, request.DeleteOptions,
			)
			return err
		},
	)
}
