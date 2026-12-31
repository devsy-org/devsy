package devcontainer

import (
	"context"
	"errors"
	"fmt"

	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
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
			plan := &teardownPlan{}
			plan.add("limited Compose project", true, func(ctx context.Context) error {
				return project.members.Delete(
					ctx,
					netlimit.ComposeDeleteOptions{RemoveVolumes: options.RemoveVolumes},
				)
			})
			r.addDeliveryTeardown(plan)
			return plan, nil
		}
	}
	return r.buildTeardownPlan(details, options), nil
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
