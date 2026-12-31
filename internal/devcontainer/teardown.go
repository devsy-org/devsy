package devcontainer

import (
	"context"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/internal/netlimit"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

var ErrTeardownPreflight = errors.New("cannot verify workspace resources for deletion")

type teardownStep struct {
	name     string
	required bool
	run      func(ctx context.Context) error
}

type teardownPlan struct {
	steps []teardownStep
}

func (t *teardownPlan) add(name string, required bool, run func(ctx context.Context) error) {
	t.steps = append(t.steps, teardownStep{name: name, required: required, run: run})
}

func (t *teardownPlan) execute(ctx context.Context) error {
	var errs []error
	for _, step := range t.steps {
		err := step.run(ctx)
		if err == nil {
			continue
		}
		if !step.required {
			log.Warnf("%s: %v", step.name, err)
			continue
		}
		errs = append(errs, fmt.Errorf("%s: %w", step.name, err))
	}
	return errors.Join(errs...)
}

func (r *runner) deletePlan(
	ctx context.Context,
	details *config.ContainerDetails,
	options DeleteOptions,
) (*teardownPlan, error) {
	if d, ok := r.driver.(driver.DockerHelperProvider); ok && !r.isImportedWorkspace() {
		project, err := r.inspectComposeProject(ctx, details, "", d)
		if err != nil {
			return nil, err
		}
		if err := r.verifyComposeMembers(project.members); err != nil {
			return nil, err
		}
		if project.limited {
			return r.limitedTeardown(ctx, project.members, details, options)
		}
		if err := r.checkRemainingProject(ctx, details, d, options); err != nil {
			log.Warnf("leaving workspace resources unchanged: %v", err)
			return nil, err
		}
	}
	return r.buildTeardownPlan(details, options), nil
}

func (r *runner) limitedTeardown(
	ctx context.Context,
	members netlimit.ComposeContainers,
	details *config.ContainerDetails,
	options DeleteOptions,
) (*teardownPlan, error) {
	cleanup := netlimit.ComposeDeleteOptions{RemoveVolumes: options.RemoveVolumes}
	if details == nil {
		if err := members.CheckMissingPrimary(ctx, cleanup); err != nil {
			log.Warnf("leaving workspace resources unchanged: %v", err)
			return nil, err
		}
		cleanup.RemoveVolumes = false
	}
	plan := &teardownPlan{}
	plan.add("limited Compose project", true, func(ctx context.Context) error {
		return members.Delete(ctx, cleanup)
	})
	r.addDeliveryTeardown(plan)
	return plan, nil
}

func savedComposeProject(ws *provider.Workspace) (string, error) {
	result, err := provider.LoadWorkspaceResult(ws.Context, ws.ID)
	if err != nil || result == nil || result.ContainerDetails == nil {
		return "", err
	}
	return result.ContainerDetails.Config.Labels[pkgconfig.ComposeProjectLabel], nil
}

func (r *runner) checkRemainingProject(
	ctx context.Context,
	details *config.ContainerDetails,
	d driver.DockerHelperProvider,
	options DeleteOptions,
) error {
	info := r.workspaceConfig
	if details != nil || info.Agent.Local != pkgconfig.BoolTrue || !info.Agent.IsDockerDriver() {
		return nil
	}
	project, err := savedComposeProject(info.Workspace)
	if err != nil || project == "" {
		return err
	}
	helper, err := d.DockerHelper()
	if err != nil {
		return err
	}
	inventory := netlimit.Compose{Docker: netlimit.HelperDocker{Helper: helper}, Project: project}
	cleanup := netlimit.ComposeDeleteOptions{RemoveVolumes: options.RemoveVolumes}
	if err := inventory.CheckRemoval(ctx, cleanup); err != nil {
		return fmt.Errorf(
			"main container missing; inspect Compose project %q before retrying: %w",
			project,
			err,
		)
	}
	return nil
}

func (r *runner) buildTeardownPlan(
	details *config.ContainerDetails,
	options DeleteOptions,
) *teardownPlan {
	plan := &teardownPlan{}

	if r.isImportedWorkspace() {
		log.Debug("skipping container deletion, since it was not created by Devsy")
	} else if details != nil {
		r.addContainerTeardown(plan, details, options)
	}
	r.addLeftoverTeardown(plan)

	return plan
}

func (r *runner) addContainerTeardown(
	plan *teardownPlan,
	details *config.ContainerDetails,
	options DeleteOptions,
) {
	if isCompose, projectName := getDockerComposeProject(details); isCompose {
		plan.add("docker compose project", true, func(ctx context.Context) error {
			return r.deleteDockerCompose(ctx, projectName, options.RemoveVolumes)
		})
		return
	}

	if options.RemoveVolumes {
		log.Debugf("--remove-volumes only removes declared volumes for docker compose workspaces")
	}
	if details.State.Status == config.ContainerStatusRunning {
		plan.add("stop devcontainer", true, func(ctx context.Context) error {
			return r.driver.StopDevContainer(ctx, r.id)
		})
	}
	plan.add("delete devcontainer", true, func(ctx context.Context) error {
		return r.driver.DeleteDevContainer(ctx, r.id)
	})
}

func (r *runner) addDeliveryTeardown(plan *teardownPlan) {
	plan.add("delivery volume cleanup", false, func(ctx context.Context) error {
		return r.newAgentDelivery().Cleanup(ctx, r.id)
	})
}

func (r *runner) addLeftoverTeardown(plan *teardownPlan) {
	r.addDeliveryTeardown(plan)
	plan.add("imported devcontainer cleanup", false, func(ctx context.Context) error {
		return r.cleanupImportedDevContainer()
	})
}

func (r *runner) findTeardownContainer(
	ctx context.Context,
) (*config.ContainerDetails, error) {
	if r.isImportedWorkspace() {
		return nil, nil
	}
	return r.driver.FindDevContainer(ctx, r.id)
}

func (r *runner) isImportedWorkspace() bool {
	return r.workspaceConfig != nil &&
		r.workspaceConfig.Workspace != nil &&
		r.workspaceConfig.Workspace.Source.Container != ""
}
