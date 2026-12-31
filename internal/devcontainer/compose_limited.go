package devcontainer

import (
	"context"
	"fmt"
	"path/filepath"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/devsy-org/devsy/internal/driver/drivercreate"
	"github.com/devsy-org/devsy/internal/netlimit"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

func DetectLocalComposeLimit(
	ctx context.Context,
	info *provider.AgentWorkspaceInfo,
) (string, error) {
	if project := info.CLIOptions.LimitedComposeProject; project != "" {
		return project, nil
	}
	if !info.Agent.IsDockerDriver() || info.Agent.Local != pkgconfig.BoolTrue ||
		info.Workspace == nil {
		return "", nil
	}
	state, err := netlimit.Load(info.Workspace.Context, info.Workspace.ID)
	if err != nil {
		return "", err
	}
	if state != nil && state.ComposeProject() != "" {
		return state.ComposeProject(), nil
	}
	return detectAttachedComposeLimit(ctx, info)
}

func detectAttachedComposeLimit(
	ctx context.Context,
	info *provider.AgentWorkspaceInfo,
) (string, error) {
	bundle, err := drivercreate.New(ctx, info)
	if err != nil {
		return "", err
	}
	r := runner{
		driver:          bundle.Runtime,
		id:              GetRunnerIDFromWorkspace(info.Workspace),
		workspaceConfig: info,
	}
	_, limited, err := r.findLimitedCompose(ctx, "")
	if err != nil {
		return "", err
	}
	return limited.Name(), nil
}

func (r *runner) findLimitedCompose(
	ctx context.Context,
	project string,
) (*config.ContainerDetails, netlimit.ComposeContainers, error) {
	d, dockerBacked := r.driver.(driver.DockerHelperProvider)
	if !dockerBacked && project == "" {
		return nil, netlimit.ComposeContainers{}, nil
	}
	if !dockerBacked {
		return nil, netlimit.ComposeContainers{}, netlimit.ErrLimitedComposeContainer
	}
	details, err := r.Find(ctx)
	if err != nil {
		return nil, netlimit.ComposeContainers{}, err
	}
	inventory, err := r.inspectComposeProject(ctx, details, project, d)
	return details, inventory.limitedMembers(), err
}

type composeInventory struct {
	members netlimit.ComposeContainers
	limited bool
}

func (p composeInventory) limitedMembers() netlimit.ComposeContainers {
	if p.limited {
		return p.members
	}
	return netlimit.ComposeContainers{}
}

func (r *runner) inspectComposeProject(
	ctx context.Context,
	details *config.ContainerDetails,
	explicit string,
	d driver.DockerHelperProvider,
) (composeInventory, error) {
	project := explicit
	if project == "" && details != nil {
		project = details.Config.Labels[pkgconfig.ComposeProjectLabel]
		if project == "" {
			return composeInventory{}, nil
		}
	}
	helper, err := d.DockerHelper()
	if err != nil {
		return composeInventory{}, err
	}
	return r.composeMembers(ctx, netlimit.HelperDocker{Helper: helper}, project, explicit)
}

func (r *runner) composeMembers(
	ctx context.Context,
	d netlimit.Docker,
	project string,
	explicit string,
) (composeInventory, error) {
	if project == "" {
		var err error
		project, explicit, err = r.savedComposeLimit(ctx, d)
		if err != nil || project == "" {
			return composeInventory{}, err
		}
	}
	current, err := (netlimit.Compose{Docker: d, Project: project}).Containers(ctx)
	if err != nil {
		return composeInventory{}, err
	}
	return composeInventory{members: current, limited: explicit != "" || current.Limited()}, nil
}

func (r *runner) verifyComposeMembers(members netlimit.ComposeContainers) error {
	err := members.CheckLabels(func(labels map[string]string) error {
		return r.verifyExistingComposeOwner(labels, UpOptions{})
	})
	if err != nil {
		log.Warnf("leaving the Compose project unchanged: %v", err)
	}
	return err
}

func (r *runner) savedComposeLimit(
	ctx context.Context,
	d netlimit.Docker,
) (project, recorded string, err error) {
	info := r.workspaceConfig
	if info == nil || info.Workspace == nil || info.Agent.Local != pkgconfig.BoolTrue {
		return "", "", nil
	}
	ws := info.Workspace
	state, err := netlimit.Load(ws.Context, ws.ID)
	if err != nil {
		return "", "", err
	}
	if state != nil {
		return state.ComposeProject(), state.ComposeProject(), nil
	}
	if ws.UID == "" {
		return "", "", nil
	}
	project, err = netlimit.ComposeProjectOnNetwork(
		ctx,
		d,
		(&netlimit.State{UID: ws.UID}).Network(),
	)
	return project, "", err
}

func (r *runner) runLimitedCompose(
	ctx context.Context,
	params *runContainerParams,
	details *config.ContainerDetails,
	current netlimit.ComposeContainers,
) (*config.Result, error) {
	options := params.options
	if ChangesLimitedWorkspace(options.CLIOptions) {
		return nil, netlimit.ErrLimitedChange
	}
	if details == nil || details.Config.Labels[pkgconfig.ComposeProjectLabel] != current.Name() {
		return nil, netlimit.ErrLimitedComposeContainer
	}
	if r.needsTerminalSecretEnvironmentMigration(details) ||
		needsSecretFileMountMigration(details, options.SecretsMount) {
		return nil, netlimit.ErrLimitedChange
	}
	if options.TrustCheckOnly {
		return &config.Result{}, nil
	}
	return r.resumeLimitedCompose(ctx, params, details, current)
}

func ChangesLimitedWorkspace(options provider.CLIOptions) bool {
	return options.Recreate || options.Reset || options.Prebuild
}

func (r *runner) resumeLimitedCompose(
	ctx context.Context,
	params *runContainerParams,
	details *config.ContainerDetails,
	current netlimit.ComposeContainers,
) (*config.Result, error) {
	if err := r.limitedComposeSetup(params, details, current.Name()); err != nil {
		return nil, err
	}
	project := &composetypes.Project{Name: current.Name()}
	if _, err := r.verifyComposeContainer(details, project, params.parsedConfig); err != nil {
		return nil, fmt.Errorf(
			"remove the limit before replacing the Compose dev container: %w",
			err,
		)
	}
	if err := checkWSLgResume(details); err != nil {
		return nil, err
	}
	if err := r.verifyComposeMembers(current); err != nil {
		return nil, err
	}
	if err := current.Start(ctx, details.ID); err != nil {
		return nil, err
	}
	started, err := r.findLimitedRunning(ctx, details.ID)
	if err != nil {
		return nil, err
	}
	return r.finalizeComposeContainer(ctx, params, project, started)
}

func (r *runner) findLimitedRunning(
	ctx context.Context,
	id string,
) (*config.ContainerDetails, error) {
	started, err := r.Find(ctx)
	if err != nil {
		return nil, err
	}
	if started == nil || started.ID != id {
		return nil, netlimit.ErrLimitedComposeContainer
	}
	if started.State.Status != config.ContainerStatusRunning {
		return nil, fmt.Errorf(
			"limited Compose dev container is %s after start",
			started.State.Status,
		)
	}
	return started, nil
}

func (r *runner) limitedComposeSetup(
	params *runContainerParams,
	details *config.ContainerDetails,
	project string,
) error {
	last := r.workspaceConfig.LastDevContainerConfig
	if last == nil || last.Config == nil {
		return fmt.Errorf(
			"the limited Compose workspace has no saved dev container configuration; remove the limit first",
		)
	}
	raw := *last.Config
	raw.Origin = filepath.Join(r.localWorkspaceFolder, filepath.FromSlash(last.Path))
	raw.Service = details.Config.Labels[pkgconfig.ComposeServiceLabel]
	substitution := r.buildSubstitutionContext(provider.CLIOptions{}, &raw)
	substitution.Env = nil
	parsed, err := applySubstitution(substitution, &raw)
	if err != nil {
		return err
	}
	parsed.Origin = raw.Origin
	applyMountContext(substitution, parsed, provider.CLIOptions{})
	params.options.ExtraDevContainerPath = ""
	params.options.LimitedComposeProject = project
	params.options.RestrictHostAccess = true
	params.parsedConfig = &config.SubstitutedConfig{Config: parsed, Raw: &raw}
	params.substitutionContext = substitution
	return nil
}
