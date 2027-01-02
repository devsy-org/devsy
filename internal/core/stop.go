package core

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/internal/activity"
	"github.com/devsy-org/devsy/internal/ide/opener"
	"github.com/devsy-org/devsy/internal/platform"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/workspaceaddress"
	"github.com/devsy-org/devsy/internal/workspacejournal"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
)

type StopOptions struct {
	Owner       platform.OwnerFilter
	Quiescer    workspace.UpTaskQuiescer
	StillWanted func() error
}

func Journal(reporter status.Reporter, workspaceID string) status.Reporter {
	journal, err := workspacejournal.OpenDefault()
	if err != nil {
		log.Debugf("workspace operation journal unavailable: %v", err)
		return reporter
	}
	return status.Tee(
		reporter,
		status.ForPipeline(journal.Reporter(workspaceID), status.PipelineWorkspaceUp),
	)
}

type StopRequest struct {
	Config   *config.Config
	Client   client.BaseWorkspaceClient
	Reporter status.Reporter
	StopOptions
}

func Stop(ctx context.Context, request StopRequest) error {
	reporter := Journal(request.Reporter, request.Client.Workspace())
	return status.Run(
		ctx,
		reporter,
		status.Operation{Phase: status.PhaseStoppingWorkspace},
		func(ctx context.Context) error {
			return StopWorkspace(
				status.WithReporter(ctx, reporter),
				request.Config, request.Client, request.StopOptions,
			)
		},
	)
}

type stopper struct {
	config *config.Config
	client client.BaseWorkspaceClient
	opts   StopOptions
}

func StopWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	workspaceClient client.BaseWorkspaceClient,
	opts StopOptions,
) error {
	s := &stopper{config: devsyConfig, client: workspaceClient, opts: opts}
	err := s.stop(ctx)
	if err == nil {
		if proxyErr := workspace.StopSandboxProxy(ctx, workspaceClient); proxyErr != nil {
			log.Warnf("stop the network proxy: %v", proxyErr)
		}
	}
	activity.Record(
		activity.WorkspaceStop,
		workspaceClient.WorkspaceConfig(),
		err,
		activity.Detail{},
	)
	return err
}

func (s *stopper) stop(ctx context.Context) error {
	if err := s.quiesceIfWanted(ctx); err != nil {
		return err
	}

	if err := step(ctx, "Waiting for workspace lock", s.client.Lock); err != nil {
		return err
	}
	defer s.client.Unlock()

	if err := s.quiesceIfWanted(ctx); err != nil {
		return err
	}

	if err := s.stopRunning(ctx); err != nil {
		return err
	}

	opener.KillBrowserTunnel(s.client.Context(), s.client.Workspace())
	workspaceaddress.Unpublish(s.client.Context(), s.client.Workspace())
	return nil
}

func step(ctx context.Context, name string, run func(context.Context) error) error {
	return status.RunStep(ctx, status.PhaseStoppingWorkspace, name, run)
}

func (s *stopper) stopRunning(ctx context.Context) error {
	if err := s.checkRunning(ctx); err != nil {
		return err
	}

	var wasStopped bool
	err := step(ctx, "Checking shared machine", func(ctx context.Context) error {
		var err error
		wasStopped, err = s.stopSingleMachine(ctx)
		return err
	})
	if err != nil || wasStopped {
		return err
	}
	return step(ctx, "Stopping workspace resources", func(ctx context.Context) error {
		return s.client.Stop(ctx, client.StopOptions{})
	})
}

func (s *stopper) checkRunning(ctx context.Context) error {
	var state client.Status
	err := step(ctx, "Checking workspace status", func(ctx context.Context) error {
		var err error
		state, err = s.client.Status(ctx, client.StatusOptions{})
		return err
	})
	if err != nil {
		return err
	}
	if state == client.StatusRunning {
		return nil
	}
	if state == client.StatusStopped || state == client.StatusNotFound {
		workspaceaddress.Unpublish(s.client.Context(), s.client.Workspace())
	}
	project, err := workspace.DetectComposeLimit(ctx, s.client)
	if err != nil || project != "" {
		return err
	}
	return fmt.Errorf("cannot stop workspace because it is %q", state)
}

func (s *stopper) stopSingleMachine(ctx context.Context) (bool, error) {
	providerName := s.client.Provider()
	machineName := workspace.SingleMachineName(s.config, providerName)
	if !s.config.Current().IsSingleMachine(providerName) ||
		s.client.WorkspaceConfig().Machine.ID != machineName {
		return false, nil
	}

	workspaces, err := workspace.List(ctx, s.config, false, s.opts.Owner)
	if err != nil {
		return false, fmt.Errorf("list workspaces: %w", err)
	}
	if otherWorkspaceUsesMachine(workspaces, s.client.Workspace(), machineName) {
		return false, nil
	}

	machineClient, err := workspace.GetMachine(s.config, []string{machineName})
	if err != nil {
		return false, fmt.Errorf("get machine: %w", err)
	}

	err = step(ctx, "Stopping machine", func(ctx context.Context) error {
		return machineClient.Stop(ctx, client.StopOptions{})
	})
	if err != nil {
		return false, fmt.Errorf("stop machine: %w", err)
	}

	log.Debugf("stopped workspace: workspace=%s", s.client.Workspace())
	return true, nil
}

func otherWorkspaceUsesMachine(
	workspaces []*provider.Workspace,
	currentWorkspaceID, machineName string,
) bool {
	for _, ws := range workspaces {
		if ws.ID != currentWorkspaceID && ws.Machine.ID == machineName {
			return true
		}
	}
	return false
}

func (s *stopper) quiesceIfWanted(ctx context.Context) error {
	return workspace.GuardedQuiesce{
		Context:     s.client.Context(),
		WorkspaceID: s.client.Workspace(),
		StillWanted: s.opts.StillWanted,
		Quiesce:     s.quiesce,
	}.Run(ctx)
}

func (s *stopper) quiesce(ctx context.Context, workspaceID string) error {
	quiescer := s.opts.Quiescer
	if quiescer == nil {
		quiescer = workspace.StoreUpTaskQuiescer{}
	}
	if err := quiescer.Quiesce(ctx, workspaceID); err != nil {
		return fmt.Errorf(
			"cancel detached up tasks for workspace %s: %w",
			workspaceID,
			err,
		)
	}
	return nil
}
