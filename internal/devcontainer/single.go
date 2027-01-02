package devcontainer

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
	"time"

	devsyagent "github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/agent/delivery"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/daemon/agent"
	"github.com/devsy-org/devsy/internal/devcontainer/metadata"
	"github.com/devsy-org/devsy/internal/language"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/telemetry/distinctid"
	"github.com/devsy-org/devsy/internal/trust"
	"github.com/devsy-org/devsy/pkg/command"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

// dockerlessImage must be a debug variant of kaniko, the agent needs its shell.
var dockerlessImage = "ghcr.io/osscontainertools/kaniko:v1.29.4-debug" +
	"@sha256:7530b84d61662a85932d563bfc100cfa81918ec50d3ec6c779b87c30caa660df"

const dockerlessShellPath = "/busybox/sh"

// dockerlessEntrypoint waits until the agent has built the image, then lets the agent start it.
var dockerlessEntrypoint = joinShellStatements(
	startScriptTrapStatement,
	"while [ ! -f "+devsyagent.DefaultImageConfigPath+" ]",
	"do sleep 1",
	"done",
	fmt.Sprintf(
		`exec "${%s:-/usr/local/bin/devsy}" internal agent container dockerless-start "$@"`,
		pkgconfig.EnvAgentPath,
	),
)

var defaultRecoveryImage = language.MapConfig[language.None].Image

const (
	DevsyExtraEnvVar            = "DEVSY"
	RemoteContainersExtraEnvVar = "REMOTE_CONTAINERS"

	shShellPath              = "/bin/sh"
	startScriptEchoStatement = "echo Container started"
	startScriptTrapStatement = `trap "exit 0" 15`
)

// joinShellStatements joins statements into a single-line script, avoiding
// embedded newlines that get mangled by YAML/log formatting.
func joinShellStatements(statements ...string) string {
	return strings.Join(statements, "; ")
}

// DefaultEntrypoint waits for the devsy agent binary to become available
// before handing off to the container daemon.
var DefaultEntrypoint = joinShellStatements(
	fmt.Sprintf(
		`while ! command -v "${%s:-/usr/local/bin/devsy}" >/dev/null 2>&1`,
		pkgconfig.EnvAgentPath,
	),
	`do echo "waiting for devsy agent to be available"`,
	"sleep 1",
	"done",
	fmt.Sprintf(
		`exec "${%s:-/usr/local/bin/devsy}" internal agent container daemon`,
		pkgconfig.EnvAgentPath,
	),
)

// resolvedContainer holds the outputs that every code path through
// runSingleContainer must produce before handing off to setupContainer.
// Using a struct makes it impossible to forget either field.
type resolvedContainer struct {
	details      *config.ContainerDetails
	mergedConfig *config.MergedDevContainerConfig
	hostWarnings []string
}

// resolveParams bundles the arguments shared by the container resolution methods.
type resolveParams struct {
	parsedConfig        *config.SubstitutedConfig
	substitutionContext *config.SubstitutionContext
	options             UpOptions
	imageHostWarnings   []string
}

func (r *runner) runSingleContainer(
	ctx context.Context,
	runParams *runContainerParams,
) (*config.Result, error) {
	parsedConfig := runParams.parsedConfig
	substitutionContext := runParams.substitutionContext
	options := runParams.options
	timeout := runParams.timeout

	log.Debugf("starting devcontainer for workspace %s", r.id)

	substitutionContext.Userns = options.Userns
	substitutionContext.UidMap = options.UidMap
	substitutionContext.GidMap = options.GidMap

	if err := r.checkAllowedImages(
		ctx, parsedConfig, provider.BuildOptions{CLIOptions: options.CLIOptions},
	); err != nil {
		return nil, err
	}

	containerDetails, err := r.findExistingDevContainer(ctx)
	if err != nil {
		return nil, err
	}
	if containerDetails == nil && r.overlayExisting == nil {
		if err := r.checkSavedComposeProject(ctx, "", DeleteOptions{}); err != nil {
			return nil, err
		}
	}

	params := &resolveParams{
		parsedConfig:        parsedConfig,
		substitutionContext: substitutionContext,
		options:             options,
	}

	// Overlaps with the container build/start below instead of waiting.
	go r.prefetchAgentBinary(ctx)
	stop := r.prefetchImage(ctx, params, containerDetails)
	defer stop()

	// Resolve container: ensure we have a running container with merged config.
	var resolved *resolvedContainer
	err = status.Run(
		ctx,
		r.reporter,
		status.Operation{Phase: status.PhaseStartingContainer},
		func(ctx context.Context) error {
			var resolveErr error
			resolved, resolveErr = r.resolveContainer(ctx, params, containerDetails)
			return resolveErr
		},
	)
	if err != nil {
		return nil, err
	}

	return r.setupContainer(ctx, &setupContainerParams{
		rawConfig:           parsedConfig.Raw,
		containerDetails:    resolved.details,
		mergedConfig:        resolved.mergedConfig,
		substitutionContext: substitutionContext,
		timeout:             timeout,
		hostWarnings:        resolved.hostWarnings,
		secretsEnv:          params.options.SecretsEnv,
		secretsMount:        params.options.SecretsMount,
	})
}

// resolveContainer ensures a running container with merged config, either by
// reusing the existing container or creating a new one. Recreating a container
// not created by Devsy (i.e. one with an explicit ContainerID) is rejected.
func (r *runner) resolveContainer(
	ctx context.Context,
	params *resolveParams,
	containerDetails *config.ContainerDetails,
) (*resolvedContainer, error) {
	if err := r.prepareContainerRecreation(ctx, containerDetails, params); err != nil {
		return nil, err
	}
	if params.options.Recreate || containerDetails == nil {
		return r.resolveNewContainer(ctx, params)
	}

	substitutionContext := params.substitutionContext
	actual := workspaceMountDestination(
		containerDetails, substitutionContext.ContainerWorkspaceFolder, r.localWorkspaceFolder,
	)
	if actual != substitutionContext.ContainerWorkspaceFolder {
		log.Debugf(
			"container workspace mount is %s, updating from computed %s",
			actual, substitutionContext.ContainerWorkspaceFolder,
		)
		substitutionContext.ContainerWorkspaceFolder = actual
	}
	return r.resolveExistingContainer(ctx, containerDetails, params)
}

// checkRequireExisting refuses the creation or recreation of a container for a
// caller that may only resume one.
func checkRequireExisting(details *config.ContainerDetails, options UpOptions) error {
	if options.RequireExisting && (details == nil || options.Recreate) {
		return ErrRequireExistingViolated
	}
	return nil
}

func (r *runner) prepareContainerRecreation(
	ctx context.Context,
	details *config.ContainerDetails,
	params *resolveParams,
) error {
	if err := checkRequireExisting(details, params.options); err != nil {
		return err
	}
	if err := r.checkWSLgReuseFor(
		params.parsedConfig.Config, details, params.options.Recreate,
	); err != nil {
		return err
	}
	if err := r.applyDriverRecreateRequirement(ctx, details, params); err != nil {
		return err
	}
	if err := r.applyBuilderRecreateRequirement(details, params); err != nil {
		return err
	}
	if err := r.applyTerminalSecretRecreateRequirement(details, params); err != nil {
		return err
	}
	if err := r.applyFileSecretRecreateRequirement(details, params); err != nil {
		return err
	}
	if params.options.Recreate && params.parsedConfig.Config.ContainerID != "" {
		return fmt.Errorf("cannot recreate container not created by Devsy")
	}
	return r.provisioningPreflightForRecreate(ctx, params.options)
}

func (r *runner) applyBuilderRecreateRequirement(
	details *config.ContainerDetails,
	params *resolveParams,
) error {
	if details == nil || params.options.Recreate || !details.OutdatedBuilder {
		return nil
	}
	return r.scheduleContainerRecreation(
		params,
		"it is stopped and was created with an outdated builder image",
	)
}

func (r *runner) applyTerminalSecretRecreateRequirement(
	details *config.ContainerDetails,
	params *resolveParams,
) error {
	if details == nil || params.options.Recreate ||
		!r.needsTerminalSecretEnvironmentMigration(details) {
		return nil
	}
	if err := r.validateTerminalSecretEnvironmentSupport(); err != nil {
		return err
	}
	if params.parsedConfig.Config.ContainerID != "" {
		return fmt.Errorf(
			"cannot inject attached terminal secrets into externally managed container: "+
				"the container does not have the required %s tmpfs mount",
			config.SecretsEnvDir,
		)
	}
	return r.scheduleContainerRecreation(
		params,
		"attached terminal secrets require the secure runtime mount",
	)
}

func (r *runner) applyFileSecretRecreateRequirement(
	details *config.ContainerDetails,
	params *resolveParams,
) error {
	if details == nil || params.options.Recreate ||
		!needsSecretFileMountMigration(details, params.options.SecretsMount) {
		return nil
	}
	if !driver.DriverSupportsMountType(r.driver, driver.MountTypeTmpfs) {
		return fmt.Errorf(
			"the current provider does not support securely mounting workspace file secrets",
		)
	}
	if params.parsedConfig.Config.ContainerID != "" {
		return fmt.Errorf(
			"cannot inject file secrets into externally managed container: "+
				"the container does not have the required %s tmpfs mount",
			config.SecretsMountDir,
		)
	}
	return r.scheduleContainerRecreation(params, "file secrets require the secure runtime mount")
}

func (r *runner) provisioningPreflightForRecreate(ctx context.Context, options UpOptions) error {
	if !options.Recreate {
		return nil
	}
	return driver.DriverProvisioningPreflight(ctx, r.driver)
}

func (r *runner) findExistingDevContainer(
	ctx context.Context,
) (*config.ContainerDetails, error) {
	if _, dockerBacked := r.driver.(driver.DockerHelperProvider); dockerBacked {
		dockerCmd := "docker"
		if r.workspaceConfig.Agent.Docker.Path != "" {
			dockerCmd = r.workspaceConfig.Agent.Docker.Path
		}
		if !command.Exists(dockerCmd) {
			return nil, nil
		}
	}

	containerDetails, err := r.driver.FindDevContainer(ctx, r.id)
	if err != nil {
		return nil, fmt.Errorf("find dev container: %w", err)
	}
	return containerDetails, nil
}

// resolveExistingContainer handles the case where a container already exists.
// It starts the container if stopped, merges configuration from container
// metadata, and optionally reprovisions. Returns fresh container details.
func (r *runner) resolveExistingContainer(
	ctx context.Context,
	containerDetails *config.ContainerDetails,
	p *resolveParams,
) (*resolvedContainer, error) {
	r.noteRecoveryContainer(containerDetails)

	var mergedConfig *config.MergedDevContainerConfig
	var err error
	managedDriver, managed := r.driver.(driver.ManagedLifecycleDriver)
	managed = managed && managedDriver.ManagedLifecycle()
	if managed || p.options.HostTrust == trust.Ask {
		mergedConfig, err = r.mergeExistingContainerConfig(ctx, containerDetails, p)
		if err != nil {
			return nil, err
		}
		if err := r.checkMergedTrust(p, mergedConfig); err != nil {
			return nil, err
		}
	}
	if managed {
		managedDriver.SetLifecycleShutdownAction(mergedConfig.ShutdownAction)
	}

	containerDetails, err = r.ensureRunning(ctx, containerDetails)
	if err != nil {
		return nil, err
	}

	return r.completeExistingContainer(ctx, containerDetails, mergedConfig, p)
}

func (r *runner) completeExistingContainer(
	ctx context.Context,
	containerDetails *config.ContainerDetails,
	mergedConfig *config.MergedDevContainerConfig,
	p *resolveParams,
) (*resolvedContainer, error) {
	var err error
	if mergedConfig == nil {
		mergedConfig, err = r.mergeExistingContainerConfig(ctx, containerDetails, p)
		if err != nil {
			return nil, err
		}
	}

	containerDetails, err = r.reprovisionIfNeeded(ctx, containerDetails)
	if err != nil {
		return nil, err
	}

	return &resolvedContainer{
		details:      containerDetails,
		mergedConfig: mergedConfig,
	}, nil
}

// ensureRunning starts the container if it is not running and returns
// fresh container details.
func (r *runner) ensureRunning(
	ctx context.Context,
	containerDetails *config.ContainerDetails,
) (*config.ContainerDetails, error) {
	if containerDetails.State.Status == config.ContainerStatusRunning {
		return containerDetails, nil
	}

	if err := r.driver.StartDevContainer(ctx, r.id); err != nil {
		return nil, err
	}
	return r.findRunningContainerOrFail(ctx, "start")
}

// mergeExistingContainerConfig extracts image metadata from the running
// container and merges it with the parsed devcontainer configuration.
func (r *runner) mergeExistingContainerConfig(
	ctx context.Context,
	containerDetails *config.ContainerDetails,
	p *resolveParams,
) (*config.MergedDevContainerConfig, error) {
	if p.parsedConfig.Config.ContainerID != "" && containerDetails.Config.WorkingDir != "" {
		p.substitutionContext.ContainerWorkspaceFolder = containerDetails.Config.WorkingDir
	}
	if r.needsCurrentContainerIdentity() {
		return r.currentContainerIdentity(ctx, containerDetails, p)
	}
	imageMetadataConfig, err := metadata.GetImageMetadataFromContainer(
		containerDetails,
		p.substitutionContext,
	)
	if err != nil {
		return nil, err
	}

	return r.mergeContainerMetadata(ctx, imageMetadataConfig, p)
}

func (r *runner) mergeContainerMetadata(
	ctx context.Context,
	imageMetadataConfig *config.ImageMetadataConfig,
	p *resolveParams,
) (*config.MergedDevContainerConfig, error) {
	overlay, err := overlayForParsedConfig(ctx, p.parsedConfig, p.options.ExtraDevContainerPath)
	if err != nil {
		return nil, err
	}
	if imageMetadataConfig == nil {
		imageMetadataConfig = &config.ImageMetadataConfig{}
	}
	if overlay != nil {
		prependOverlayMetadata(overlay, imageMetadataConfig)
	}

	mergedConfig, err := config.MergeConfiguration(
		p.parsedConfig.Config,
		imageMetadataConfig.Config,
	)
	if err != nil {
		return nil, fmt.Errorf("merge config: %w", err)
	}

	config.MergeExtraRemoteEnvConfig(mergedConfig, overlay)

	return mergedConfig, nil
}

// reprovisionIfNeeded re-runs the devcontainer via the driver if the driver
// supports reprovisioning, and returns fresh container details.
func (r *runner) reprovisionIfNeeded(
	ctx context.Context,
	containerDetails *config.ContainerDetails,
) (*config.ContainerDetails, error) {
	d, ok := r.driver.(driver.ReprovisioningDriver)
	if !ok || !d.CanReprovision() {
		return containerDetails, nil
	}

	// ReprovisioningDriver embeds RunOptionsDriver, so d can re-run the container.
	if err := d.RunDevContainer(ctx, r.id, nil); err != nil {
		return nil, fmt.Errorf("runner driver run dev container: %w", err)
	}
	return r.findRunningContainerOrFail(ctx, "reprovision")
}

// resolveNewContainer handles the case where no container exists (or recreate
// is requested). It builds the image, runs a new container, and returns fresh
// container details.
func (r *runner) resolveNewContainer(
	ctx context.Context,
	p *resolveParams,
) (*resolvedContainer, error) {
	hostWarnings, err := r.hostWarnings(p, p.parsedConfig.Config.HostRequirements)
	if err != nil {
		return nil, err
	}

	buildInfo, mergedConfig, err := r.buildNewContainerConfig(ctx, p)
	if err != nil {
		return nil, err
	}
	hostWarnings = append(hostWarnings, p.imageHostWarnings...)

	imageEntrypoint := buildInfo.Dockerless == nil &&
		usesImageEntrypoint(mergedConfig, buildInfo.ImageDetails)
	if err := r.injectDaemonEntrypoint(
		p, mergedConfig, buildInfo.Dockerless != nil, imageEntrypoint,
	); err != nil {
		return nil, err
	}

	runOptions := r.attemptPreStartDelivery(ctx, mergedConfig, p, buildInfo)

	if seedErr := r.seedWorkspaceVolume(ctx, p); seedErr != nil {
		return nil, fmt.Errorf("seed workspace volume: %w", seedErr)
	}

	err = r.runContainer(ctx, p, containerLaunch{mergedConfig, buildInfo, runOptions})
	if err != nil {
		return nil, fmt.Errorf("runner run container: %w", err)
	}

	result := &resolvedContainer{mergedConfig: mergedConfig, hostWarnings: hostWarnings}
	if err := r.finishNewContainer(ctx, result, buildInfo, imageEntrypoint); err != nil {
		return nil, err
	}
	return result, nil
}

func (r *runner) finishNewContainer(
	ctx context.Context,
	result *resolvedContainer,
	buildInfo *config.BuildInfo,
	imageEntrypoint bool,
) error {
	containerDetails, err := r.findRunningContainerOrFail(ctx, "creation")
	if err != nil {
		return err
	}
	// New run options take precedence over metadata from an existing workspace volume.
	containerDetails.Dockerless = buildInfo.Dockerless != nil
	containerDetails.ImageEntrypoint = imageEntrypoint
	result.details = containerDetails

	if w := r.lingerWarning(ctx); w != "" {
		result.hostWarnings = append(result.hostWarnings, w)
	}
	return nil
}

func (r *runner) attemptPreStartDelivery(
	ctx context.Context,
	mergedConfig *config.MergedDevContainerConfig,
	p *resolveParams,
	buildInfo *config.BuildInfo,
) *driver.RunOptions {
	strategy := r.newAgentDelivery()
	if !preStartPhaseSupported(strategy.Phase()) {
		return nil
	}
	if _, local := strategy.(*delivery.LocalDockerDelivery); local &&
		hasVolumeRunArg(mergedConfig.RunArgs) {
		return nil
	}

	runOptions, err := r.buildRunOptionsForDelivery(
		mergedConfig,
		p.substitutionContext,
		buildInfo,
		len(p.options.SecretsMount) > 0,
	)
	if err != nil {
		log.Debugf(
			"pre-start agent delivery could not prepare run options; will use post-start: %v",
			err,
		)
		return nil
	}
	runOptions.Env = maps.Clone(runOptions.Env)
	if preStartErr := r.deliverPreStart(ctx, strategy, runOptions); preStartErr != nil {
		log.Debugf("pre-start agent delivery failed; will use post-start: %v", preStartErr)
		return nil
	}
	return runOptions
}

func preStartPhaseSupported(phase delivery.DeliveryPhase) bool {
	switch phase {
	case delivery.PhasePreStart:
		return true
	case delivery.PhasePostStart:
		log.Debug("agent delivery scheduled for post-start")
	default:
		log.Debugf("pre-start agent delivery skipped for unsupported phase %s", phase)
	}

	return false
}

var volumeRunArgFlags = []string{"--mount", "--volume", "--tmpfs", "--volumes-from", "-v"}

func hasVolumeRunArg(args []string) bool {
	for _, arg := range args {
		if strings.HasPrefix(arg, "-v") && len(arg) > 2 {
			return true
		}
		for _, flag := range volumeRunArgFlags {
			if arg == flag || strings.HasPrefix(arg, flag+"=") {
				return true
			}
		}
	}

	return false
}

func (r *runner) lingerWarning(ctx context.Context) string {
	helperProvider, ok := r.driver.(driver.DockerHelperProvider)
	if !ok {
		return ""
	}
	helper, err := helperProvider.DockerHelper()
	if err != nil {
		return ""
	}
	return helper.LingerWarning(ctx)
}

// buildNewContainerConfig builds the image and merges its metadata. Drivers
// with runner-managed recreation are torn down after the build succeeds.
func (r *runner) buildNewContainerConfig(
	ctx context.Context,
	p *resolveParams,
) (*config.BuildInfo, *config.MergedDevContainerConfig, error) {
	buildInfo, activeConfig, err := r.buildNewContainerImage(ctx, p)
	if err != nil {
		return nil, nil, err
	}

	mergedConfig, err := config.MergeConfiguration(
		activeConfig.Config,
		buildInfo.ImageMetadata.Config,
	)
	if err != nil {
		return nil, nil, fmt.Errorf("merge config: %w", err)
	}

	overlay, err := overlayForParsedConfig(ctx, p.parsedConfig, p.options.ExtraDevContainerPath)
	if err != nil {
		return nil, nil, err
	}
	config.MergeExtraRemoteEnvConfig(mergedConfig, overlay)
	if err := r.checkMergedTrust(p, mergedConfig); err != nil {
		return nil, nil, err
	}
	if err := checkRestrictedMerged(
		p.options, mergedConfig, buildInfo.ImageMetadata, p.substitutionContext.DevContainerID,
	); err != nil {
		return nil, nil, err
	}
	if err := r.validateImageRun(p, activeConfig.Config, mergedConfig, buildInfo); err != nil {
		return nil, nil, err
	}
	if err := r.preflightNewContainer(ctx, p, mergedConfig); err != nil {
		return nil, nil, err
	}
	return buildInfo, mergedConfig, nil
}

func (r *runner) buildNewContainerImage(
	ctx context.Context,
	p *resolveParams,
) (*config.BuildInfo, *config.SubstitutedConfig, error) {
	activeConfig := p.parsedConfig

	buildInfo, err := r.build(
		ctx,
		activeConfig,
		p.substitutionContext,
		p.options.toBuildOptions(),
	)
	if err != nil {
		if _, untrusted := errors.AsType[*trust.UntrustedError](err); untrusted {
			return nil, nil, err
		}
		if !p.options.Recovery {
			log.Info("dev container build failed; re-run with --recovery to " +
				"start a recovery container with features and lifecycle commands disabled")
			return nil, nil, clierr.Recoverable(fmt.Errorf("build image: %w", err))
		}
		buildInfo, activeConfig, err = r.buildRecoveryContainerConfig(ctx, p, err)
		if err != nil {
			return nil, nil, err
		}
		r.recovering = true
	}

	return buildInfo, activeConfig, nil
}

func (r *runner) validateImageRun(
	p *resolveParams,
	parsedConfig *config.DevContainerConfig,
	mergedConfig *config.MergedDevContainerConfig,
	buildInfo *config.BuildInfo,
) error {
	if d, ok := r.driver.(driver.ManagedLifecycleDriver); ok && d.ManagedLifecycle() {
		d.SetLifecycleShutdownAction(mergedConfig.ShutdownAction)
	}
	if err := r.validateManagedTimeoutTopology(mergedConfig, buildInfo); err != nil {
		return err
	}
	validator, validates := r.driver.(driver.ImageRunValidator)
	if !validates {
		return nil
	}
	var options *driver.RunOptions
	var err error
	if buildInfo.Dockerless != nil {
		options, err = r.getDockerlessRunOptions(
			mergedConfig,
			p.substitutionContext,
			buildInfo,
			len(p.options.SecretsMount) > 0,
		)
	} else {
		options, err = r.getRunOptions(
			mergedConfig,
			p.substitutionContext,
			buildInfo,
			len(p.options.SecretsMount) > 0,
		)
	}
	if err != nil {
		return fmt.Errorf("validate image run options: %w", err)
	}
	return validator.ValidateRunImageDevContainer(
		&driver.RunImageDevContainerParams{
			WorkspaceID:          r.id,
			Options:              options,
			ParsedConfig:         parsedConfig,
			LocalWorkspaceFolder: r.localWorkspaceFolder,
		},
	)
}

func (r *runner) preflightNewContainer(
	ctx context.Context,
	p *resolveParams,
	mergedConfig *config.MergedDevContainerConfig,
) error {
	reqs := inheritedRequirements(
		p.parsedConfig.Config.HostRequirements,
		mergedConfig.HostRequirements,
	)
	warnings, err := r.hostWarnings(p, reqs)
	if err != nil {
		return err
	}
	p.imageHostWarnings = warnings
	if p.options.Recreate {
		return r.deleteForRecreate(ctx)
	}
	return nil
}

func inheritedRequirements(project, merged *config.HostRequirements) *config.HostRequirements {
	if project == nil || merged == nil {
		return merged
	}
	extra := *merged
	if extra.CPUs <= project.CPUs {
		extra.CPUs = 0
	}
	if extra.Memory == project.Memory {
		extra.Memory = ""
	}
	if extra.Storage == project.Storage {
		extra.Storage = ""
	}
	if sameGPURequirement(extra.GPU, project.GPU) {
		extra.GPU = nil
	}
	if extra == (config.HostRequirements{}) {
		return nil
	}
	return &extra
}

func sameGPURequirement(a, b *config.GPURequirement) bool {
	return a == b || a != nil && b != nil && *a == *b
}

func (r *runner) hostWarnings(p *resolveParams, reqs *config.HostRequirements) ([]string, error) {
	if reqs == nil {
		return nil, nil
	}
	if _, ok := r.driver.(driver.HostRequirementsScheduler); ok {
		return nil, nil
	}

	hostWarnings, hostErr := config.ValidateHostRequirements(
		reqs,
		config.SystemHostInfo{},
		p.substitutionContext.LocalWorkspaceFolder,
	)
	if hostErr != nil {
		if !p.options.SkipHostRequirements {
			return nil, hostErr
		}
		hostWarnings = append(hostWarnings, hostErr.Error())
	}
	return hostWarnings, nil
}

// deleteForRecreate removes the existing container before recreating it.
// The runtime policy selects deletion or stopping.
func (r *runner) deleteForRecreate(ctx context.Context) error {
	if err := r.refuseLimitedRecreate(ctx); err != nil {
		return err
	}
	if r.overlayExisting != nil {
		if err := r.teardownOverlayExisting(ctx); err != nil {
			return err
		}
		r.overlayExisting = nil
		return nil
	}
	return r.recreateByMode(ctx)
}

func (r *runner) refuseLimitedRecreate(ctx context.Context) error {
	details, err := r.driver.FindDevContainer(ctx, r.id)
	if err != nil {
		return fmt.Errorf("find dev container: %w", err)
	}
	if details != nil && netlimit.HasLimitNetwork(details) {
		return netlimit.ErrLimitedChange
	}
	return nil
}

func (r *runner) recreateByMode(ctx context.Context) error {
	switch driver.DriverRecreateMode(r.driver) {
	case driver.RecreateDelete:
		if err := r.Delete(ctx, DeleteOptions{}); err != nil {
			return fmt.Errorf("delete devcontainer: %w", err)
		}
		return nil

	case driver.RecreateOnRun:
		return nil
	case driver.RecreateStop:
		if err := r.driver.StopDevContainer(ctx, r.id); err != nil {
			return fmt.Errorf("stop devcontainer: %w", err)
		}
		return nil
	default:
		return fmt.Errorf("unsupported recreate mode %q", driver.DriverRecreateMode(r.driver))
	}
}

// injectDaemonEntrypoint adds the workspace daemon config to the container
// environment for Platform workspaces and for drivers whose main process is the
// managed lifecycle daemon.
func (r *runner) injectDaemonEntrypoint(
	p *resolveParams,
	mergedConfig *config.MergedDevContainerConfig,
	dockerless, imageEntrypoint bool,
) error {
	lifecycle, err := r.lifecycleOptions(mergedConfig, dockerless, imageEntrypoint)
	if err != nil {
		return err
	}
	if !r.managedLifecycle() {
		return nil
	}

	data, err := agent.GetEncodedWorkspaceDaemonConfig(
		agent.WorkspaceDaemonInput{
			MergedConfig: mergedConfig,
			Lifecycle:    lifecycle,
		},
	)
	if err != nil {
		return fmt.Errorf("build daemon config: %w", err)
	}
	mergedConfig.ContainerEnv[pkgconfig.EnvWorkspaceDaemonConfig] = data
	return nil
}

// validateManagedTimeoutTopology rejects configurations in which the managed
// daemon would not be the process whose exit stops the container.
func (r *runner) validateManagedTimeoutTopology(
	mergedConfig *config.MergedDevContainerConfig,
	buildInfo *config.BuildInfo,
) error {
	if !r.managedLifecycle() {
		return nil
	}
	timeout, err := r.effectiveContainerTimeout(mergedConfig.ShutdownAction)
	if err != nil || timeout == 0 {
		return err
	}
	return managedTimeoutConflict(timeout, mergedConfig, buildInfo)
}

func managedTimeoutConflict(
	timeout time.Duration,
	mergedConfig *config.MergedDevContainerConfig,
	buildInfo *config.BuildInfo,
) error {
	_, err := agent.ResolveManagedLifecycle(
		timeout,
		buildInfo.Dockerless != nil,
		usesImageEntrypoint(mergedConfig, buildInfo.ImageDetails),
	)
	return err
}

func (r *runner) managedLifecycle() bool {
	d, ok := r.driver.(driver.ManagedLifecycleDriver)
	return ok && d.ManagedLifecycle()
}

func (r *runner) lifecycleOptions(
	mergedConfig *config.MergedDevContainerConfig,
	dockerless, imageEntrypoint bool,
) (agent.LifecycleOptions, error) {
	if !r.managedLifecycle() {
		return agent.LifecycleOptions{}, nil
	}
	timeout, err := r.effectiveContainerTimeout(mergedConfig.ShutdownAction)
	if err != nil {
		return agent.LifecycleOptions{}, err
	}
	return agent.ResolveManagedLifecycle(timeout, dockerless, imageEntrypoint)
}

func (r *runner) effectiveContainerTimeout(shutdownAction string) (time.Duration, error) {
	agentConfig := r.workspaceConfig.Agent
	return agent.ResolveInactivityTimeout(agent.TimeoutInputs{
		Canonical:      agentConfig.ContainerTimeout,
		Legacy:         agentConfig.Kubernetes.InactivityTimeout,
		ShutdownAction: shutdownAction,
		DisableDaemon:  r.workspaceConfig.CLIOptions.DisableDaemon,
	})
}

// findRunningContainerOrFail re-fetches container details from the driver and
// returns an error if the container cannot be found. Use after any operation
// that changes container state (start, create, reprovision) to ensure callers
// always receive current, non-nil details.
func (r *runner) findRunningContainerOrFail(
	ctx context.Context,
	operation string,
) (*config.ContainerDetails, error) {
	details, err := r.driver.FindDevContainer(ctx, r.id)
	if err != nil {
		return nil, fmt.Errorf("find dev container after %s: %w", operation, err)
	}
	if details == nil {
		return nil, fmt.Errorf("dev container %s not found after %s", r.id, operation)
	}
	// A terminal object must not satisfy startup when the daemon owns the lifecycle.
	if r.managedLifecycle() && details.State.Status != config.ContainerStatusRunning {
		return nil, fmt.Errorf(
			"dev container %s is %s after %s, not running",
			r.id, details.State.Status, operation,
		)
	}
	return details, nil
}

const (
	mountTypeBind    = "bind"
	gitPointerName   = ".git"
	mountTypeVolume  = "volume"
	workspacesPrefix = "/workspaces/"
)

// workspaceMountDestination returns the container-side destination of the
// workspace bind mount, or "" if none is found. This is used to prefer the
// actual container mount path over the recomputed one after a rename.
func workspaceMountDestination(
	containerDetails *config.ContainerDetails,
	computed, localFolder string,
) string {
	candidates := workspaceBinds(containerDetails)
	destinations := make([]string, 0, len(candidates))
	for _, mount := range candidates {
		destinations = append(destinations, mount.Destination)
	}
	if len(destinations) == 0 || slices.Contains(destinations, computed) {
		return computed
	}
	for _, mount := range candidates {
		if mount.Source == localFolder {
			return mount.Destination
		}
	}
	return slices.MinFunc(destinations, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(a), len(b)), cmp.Compare(a, b))
	})
}

func workspaceBinds(containerDetails *config.ContainerDetails) []config.ContainerMount {
	var binds []config.ContainerMount
	for _, mount := range containerDetails.Mounts {
		if mount.Type == mountTypeBind && strings.HasPrefix(mount.Destination, workspacesPrefix) &&
			path.Base(mount.Destination) != gitPointerName {
			binds = append(binds, mount)
		}
	}
	return binds
}

func (r *runner) buildRunOptionsForDelivery(
	mergedConfig *config.MergedDevContainerConfig,
	substitutionContext *config.SubstitutionContext,
	buildInfo *config.BuildInfo,
	secretsMountRequired bool,
) (*driver.RunOptions, error) {
	if buildInfo.Dockerless != nil {
		return r.getDockerlessRunOptions(
			mergedConfig, substitutionContext, buildInfo, secretsMountRequired,
		)
	}
	return r.getRunOptions(mergedConfig, substitutionContext, buildInfo, secretsMountRequired)
}

func (r *runner) deliverPreStart(
	ctx context.Context,
	strategy delivery.AgentDelivery,
	runOptions *driver.RunOptions,
) error {
	binarySource, err := r.newBinarySource()
	if err != nil {
		return fmt.Errorf("create binary source: %w", err)
	}

	arch, err := r.deliveryArch(ctx)
	if err != nil {
		return err
	}

	return strategy.DeliverPreStart(ctx, delivery.PreStartOptions{
		WorkspaceID:  r.id,
		RunOptions:   runOptions,
		BinarySource: binarySource,
		Arch:         arch,
	})
}

// seedWorkspaceVolume populates a named workspace volume from the local source
// folder when the workspace source is a local folder and workspaceMount is a
// named volume. This gives an isolated, disposable snapshot of the working
// tree. It is skipped for git/image sources, bind mounts, and volumes devsy
// does not manage. A reset removes the managed volume so it is re-seeded.
func (r *runner) seedWorkspaceVolume(ctx context.Context, p *resolveParams) error {
	if r.workspaceConfig == nil || r.workspaceConfig.Workspace == nil {
		return nil
	}
	if r.workspaceConfig.Workspace.Source.LocalFolder == "" {
		return nil
	}

	mount := parseWorkspaceMount(p.substitutionContext)
	if mount == nil || mount.Type != "volume" || mount.Source == "" {
		return nil
	}

	seeder, ok := r.newAgentDelivery().(delivery.WorkspaceVolumeSeeder)
	if !ok {
		log.Debugf("delivery strategy cannot seed workspace volumes; skipping")
		return nil
	}

	return seeder.SeedWorkspaceVolume(ctx, delivery.WorkspaceSeedOptions{
		WorkspaceID: r.id,
		VolumeName:  mount.Source,
		SourceDir:   r.localWorkspaceFolder,
		Reset:       r.workspaceConfig.CLIOptions.Reset,
	})
}

type containerLaunch struct {
	mergedConfig *config.MergedDevContainerConfig
	buildInfo    *config.BuildInfo
	runOptions   *driver.RunOptions
}

func (r *runner) runContainer(
	ctx context.Context,
	p *resolveParams,
	launch containerLaunch,
) error {
	mergedConfig := launch.mergedConfig
	runOptions, err := r.resolveLaunchRunOptions(p, launch)
	if err != nil {
		return err
	}

	runOptions.Labels = append(
		runOptions.Labels,
		overlayStructureLabel+"="+structuralSignature(p.parsedConfig.Config),
	)
	wslgLabels, err := r.wslgLabels()
	if err != nil {
		return err
	}
	for key, value := range wslgLabels {
		runOptions.Labels = append(runOptions.Labels, key+"="+value)
	}
	r.addGitWorktreeMounts(p, runOptions)
	runOptions.AllowRecreate = p.options.Recreate
	runOptions.Env = r.addExtraEnvVars(runOptions.Env)
	if r.needsCurrentContainerIdentity() {
		runOptions.Labels = append(runOptions.Labels, metadata.CreationConfigLabel+"="+stringTrue)
	}

	// Image drivers (Docker, Apple) build and run a local OCI image.
	if imageDriver, ok := r.driver.(driver.ImageRunner); ok {
		return imageDriver.RunImageDevContainer(ctx, &driver.RunImageDevContainerParams{
			WorkspaceID:          r.id,
			DefaultContainerName: identityContainerName(r.id, r.idLabels),
			Options:              runOptions,
			ParsedConfig:         withResolvedUser(p.parsedConfig.Config, mergedConfig),
			IDE:                  r.workspaceConfig.Workspace.IDE.Name,
			IDEOptions:           r.workspaceConfig.Workspace.IDE.Options,
			LocalWorkspaceFolder: r.localWorkspaceFolder,
			GPUAvailability:      r.workspaceConfig.CLIOptions.GPUAvailability,
		})
	}

	// Other drivers (Kubernetes, custom) run the devcontainer from RunOptions.
	if runDriver, ok := r.driver.(driver.RunOptionsDriver); ok {
		return runDriver.RunDevContainer(ctx, r.id, runOptions)
	}

	return fmt.Errorf("driver does not support running a devcontainer")
}

func (r *runner) resolveLaunchRunOptions(
	p *resolveParams,
	launch containerLaunch,
) (*driver.RunOptions, error) {
	if launch.runOptions != nil {
		return launch.runOptions, nil
	}
	hasSecrets := len(p.options.SecretsMount) > 0
	if launch.buildInfo.Dockerless != nil {
		runOptions, err := r.getDockerlessRunOptions(
			launch.mergedConfig, p.substitutionContext, launch.buildInfo, hasSecrets,
		)
		if err != nil {
			return nil, fmt.Errorf("build dockerless run options: %w", err)
		}

		return runOptions, nil
	}
	runOptions, err := r.getRunOptions(
		launch.mergedConfig, p.substitutionContext, launch.buildInfo, hasSecrets,
	)
	if err != nil {
		return nil, fmt.Errorf("build run options: %w", err)
	}

	return runOptions, nil
}

// withResolvedUser returns a copy of parsedConfig carrying the effective user
// identity from the merged config. remoteUser/containerUser/updateRemoteUserUID
// often come from image metadata rather than the raw devcontainer.json, so the
// container UID/GID remap must see the merged values or it silently skips.
func withResolvedUser(
	parsedConfig *config.DevContainerConfig,
	mergedConfig *config.MergedDevContainerConfig,
) *config.DevContainerConfig {
	resolved := config.CloneDevContainerConfig(parsedConfig)
	resolved.RemoteUser = mergedConfig.RemoteUser
	resolved.ContainerUser = mergedConfig.ContainerUser
	resolved.UpdateRemoteUserUID = mergedConfig.UpdateRemoteUserUID
	return resolved
}

// parseWorkspaceMount parses the substituted workspace mount, returning nil when
// it has been suppressed via an empty workspaceMount.
func parseWorkspaceMount(substitutionContext *config.SubstitutionContext) *config.Mount {
	if substitutionContext.WorkspaceMount == "" {
		return nil
	}
	parsed := config.ParseMount(substitutionContext.WorkspaceMount)
	return &parsed
}

// workspaceUID returns the workspace UID, or an empty string when unavailable.
func (r *runner) workspaceUID() string {
	if r.workspaceConfig != nil && r.workspaceConfig.Workspace != nil {
		return r.workspaceConfig.Workspace.UID
	}
	return ""
}

// dockerlessEnv builds the environment for a dockerless build container,
// combining the kaniko/dockerless settings with the merged container env.
func (r *runner) dockerlessEnv(
	mergedConfig *config.MergedDevContainerConfig,
	buildInfo *config.BuildInfo,
) (map[string]string, error) {
	env := map[string]string{
		"DOCKERLESS":            stringTrue,
		"DOCKERLESS_CONTEXT":    buildInfo.Dockerless.Context,
		"DOCKERLESS_DOCKERFILE": buildInfo.Dockerless.Dockerfile,
		"GODEBUG":               "http2client=0", // https://github.com/GoogleContainerTools/kaniko/issues/875
		// The builder image sets this, but it would also apply to the workspace.
		"DOCKER_CONFIG": "",
	}
	maps.Copy(env, mergedConfig.ContainerEnv)
	if buildInfo.Dockerless.Target != "" {
		env["DOCKERLESS_TARGET"] = buildInfo.Dockerless.Target
	}
	if len(buildInfo.Dockerless.BuildArgs) > 0 {
		out, err := json.Marshal(config.ObjectToList(buildInfo.Dockerless.BuildArgs))
		if err != nil {
			return nil, fmt.Errorf("marshal build args: %w", err)
		}
		env["DOCKERLESS_BUILD_ARGS"] = string(out)
	}
	return env, nil
}

func (r *runner) getDockerlessRunOptions(
	mergedConfig *config.MergedDevContainerConfig,
	substitutionContext *config.SubstitutionContext,
	buildInfo *config.BuildInfo,
	secretsMountRequired bool,
) (*driver.RunOptions, error) {
	workspaceMountPtr := parseWorkspaceMount(substitutionContext)

	// add metadata as label here
	marshalled, err := metadata.MarshalImageMetadata(buildInfo.ImageMetadata.Raw)
	if err != nil {
		return nil, fmt.Errorf("marshal config: %w", err)
	}

	env, err := r.dockerlessEnv(mergedConfig, buildInfo)
	if err != nil {
		return nil, err
	}

	image := dockerlessImage
	if r.workspaceConfig != nil && r.workspaceConfig.Agent.Dockerless.Image != "" {
		image = r.workspaceConfig.Agent.Dockerless.Image
	}

	mounts, err := r.dockerlessMounts(mergedConfig, secretsMountRequired)
	if err != nil {
		return nil, err
	}

	// build run options
	return &driver.RunOptions{
		UID:        r.workspaceUID(),
		Image:      image,
		User:       containerRootUser,
		RemoteUser: effectiveRemoteUser(mergedConfig, buildInfo.Dockerless.User),
		Dockerless: true,
		Entrypoint: dockerlessShellPath,
		Cmd: []string{
			"-c", dockerlessEntrypoint, "-",
			"--user", buildInfo.Dockerless.User,
			"--", dockerlessShellPath, "-c", GetStartScript(mergedConfig), "-",
		},
		Env:         env,
		CapAdd:      mergedConfig.CapAdd,
		SecurityOpt: mergedConfig.SecurityOpt,
		Labels: []string{
			metadata.ImageMetadataLabel + "=" + string(marshalled),
			config.UserLabel + "=" + buildInfo.Dockerless.User,
		},
		Privileged:       mergedConfig.Privileged,
		Init:             mergedConfig.Init,
		HostRequirements: r.requestedHostRequirements(mergedConfig),
		WorkspaceMount:   workspaceMountPtr,
		Mounts:           mounts,
		Userns:           substitutionContext.Userns,
		UidMap:           substitutionContext.UidMap,
		GidMap:           substitutionContext.GidMap,
	}, nil
}

func (r *runner) runLabels(marshalled []byte, imageUser string) []string {
	labels := []string{
		metadata.ImageMetadataLabel + "=" + string(marshalled),
		config.UserLabel + "=" + imageUser,
	}
	if r.recovering {
		labels = append(labels, pkgconfig.DockerRecoveryLabel+"="+pkgconfig.LabelValueTrue)
	}
	return labels
}

func (r *runner) dockerlessMounts(
	mergedConfig *config.MergedDevContainerConfig,
	secretsMountRequired bool,
) ([]*config.Mount, error) {
	// we need to add an extra mount here, because otherwise the build config might get lost
	mounts := mergedConfig.Mounts
	mounts = append(mounts, &config.Mount{
		Type:   "volume",
		Source: "dockerless-" + r.id,
		Target: "/workspaces/.dockerless",
	})
	return r.withSecretsMount(mounts, secretsMountRequired)
}

func (r *runner) getRunOptions(
	mergedConfig *config.MergedDevContainerConfig,
	substitutionContext *config.SubstitutionContext,
	buildInfo *config.BuildInfo,
	secretsMountRequired bool,
) (*driver.RunOptions, error) {
	workspaceMountPtr := parseWorkspaceMount(substitutionContext)

	// add metadata as label here
	marshalled, err := metadata.MarshalImageMetadata(buildInfo.ImageMetadata.Raw)
	if err != nil {
		return nil, fmt.Errorf("marshal config: %w", err)
	}

	// build labels & entrypoint
	entrypoint, cmd := GetContainerEntrypointAndArgs(mergedConfig, buildInfo.ImageDetails)

	// Get user from image details if available, otherwise use empty string
	imageUser := ""
	if buildInfo.ImageDetails != nil {
		imageUser = buildInfo.ImageDetails.Config.User
	}

	labels := r.runLabels(marshalled, imageUser)

	user := imageUser
	if mergedConfig.ContainerUser != "" {
		user = mergedConfig.ContainerUser
	}

	if err := resolveContainerEnv(mergedConfig, buildInfo); err != nil {
		return nil, err
	}

	mounts, err := r.withSecretsMount(mergedConfig.Mounts, secretsMountRequired)
	if err != nil {
		return nil, err
	}

	return &driver.RunOptions{
		UID:             r.workspaceUID(),
		Image:           buildInfo.ImageName,
		ImageBuilt:      buildInfo.BuiltLocally,
		User:            user,
		RemoteUser:      effectiveRemoteUser(mergedConfig, user),
		ImageEntrypoint: usesImageEntrypoint(mergedConfig, buildInfo.ImageDetails),
		Entrypoint:      entrypoint,
		Cmd:             cmd,
		Env:             mergedConfig.ContainerEnv,
		CapAdd:          mergedConfig.CapAdd,
		Labels:          labels,
		Privileged:      mergedConfig.Privileged,
		Init:            mergedConfig.Init,
		WorkspaceMount:  workspaceMountPtr,
		SecurityOpt:     mergedConfig.SecurityOpt,
		Mounts:          mounts,
		Userns:          substitutionContext.Userns,
		UidMap:          substitutionContext.UidMap,
		GidMap:          substitutionContext.GidMap,
		Platform:        r.workspaceConfig.CLIOptions.RunPlatform,

		HostRequirements: r.requestedHostRequirements(mergedConfig),
	}, nil
}

func (r *runner) requestedHostRequirements(
	mergedConfig *config.MergedDevContainerConfig,
) *config.HostRequirements {
	if r.workspaceConfig != nil && r.workspaceConfig.CLIOptions.SkipHostRequirements {
		return nil
	}

	return mergedConfig.HostRequirements
}

// resolveContainerEnv resolves ${containerEnv:VAR} references in containerEnv
// against the image's inspected environment. ${containerWorkspaceFolder} and
// ${containerWorkspaceFolderBasename} are already substituted upstream.
func resolveContainerEnv(
	mergedConfig *config.MergedDevContainerConfig,
	buildInfo *config.BuildInfo,
) error {
	var imageEnv []string
	if buildInfo.ImageDetails != nil {
		imageEnv = buildInfo.ImageDetails.Config.Env
	}
	resolved, err := config.ResolveContainerEnvFromImage(mergedConfig.ContainerEnv, imageEnv)
	if err != nil {
		return fmt.Errorf("resolve containerEnv from image: %w", err)
	}
	mergedConfig.ContainerEnv = resolved

	return nil
}

func (r *runner) withSecretsMount(
	mounts []*config.Mount,
	secretsMountRequired bool,
) ([]*config.Mount, error) {
	mount, err := secretsMount(
		secretsMountRequired,
		driver.DriverSupportsMountType(r.driver, driver.MountTypeTmpfs),
	)
	if err != nil {
		return nil, err
	}
	if mount != nil {
		mounts = append(mounts, mount)
	}
	envMount, err := r.secretsEnvironmentMount()
	if err != nil {
		return nil, err
	}
	if envMount != nil {
		mounts = append(mounts, envMount)
	}
	return mounts, nil
}

// Values must never touch a persistent layer, so an unsupported driver is an
// error rather than a silent skip.
func secretsMount(required, supported bool) (*config.Mount, error) {
	if !required {
		return nil, nil
	}

	if !supported {
		return nil, fmt.Errorf(
			"the current provider does not support mounting secrets as files (--secret type=mount); " +
				"use type=env instead",
		)
	}

	return &config.Mount{
		Type:   driver.MountTypeTmpfs,
		Target: config.SecretsMountDir,
		Other:  []string{"tmpfs-mode=0755"},
	}, nil
}

func (r *runner) secretsEnvironmentMount() (*config.Mount, error) {
	if r.workspaceConfig == nil || len(r.workspaceConfig.CLIOptions.TerminalSecretEnvNames) == 0 {
		return nil, nil
	}
	return secretsEnvironmentTmpfsMount(
		true,
		driver.DriverSupportsMountType(r.driver, driver.MountTypeTmpfs),
	)
}

func secretsEnvironmentTmpfsMount(enabled, supported bool) (*config.Mount, error) {
	if !enabled {
		return nil, nil
	}
	if !supported {
		return nil, terminalSecretEnvironmentUnsupportedError()
	}
	return &config.Mount{
		Type:   driver.MountTypeTmpfs,
		Target: config.SecretsEnvDir,
		Other:  []string{"tmpfs-mode=0700"},
	}, nil
}

// add environment variables that signals that we are in a remote container
// (vscode compatibility) and specifically that we are using devsy.
func (r *runner) addExtraEnvVars(env map[string]string) map[string]string {
	if env == nil {
		env = make(map[string]string)
	}

	env[DevsyExtraEnvVar] = stringTrue
	env[RemoteContainersExtraEnvVar] = stringTrue
	r.addWorkspaceEnvVars(env)

	addTelemetryEnv(env)

	return env
}

// addTelemetryEnv hands the host's analytics opt-out to the workspace, so the
// agent inside it stays quiet too. Without one it shares the host identity.
func addTelemetryEnv(env map[string]string) {
	if !addTelemetryOptOut(env) {
		env[pkgconfig.EnvTelemetryDistinctID] = distinctid.Get()
	}
}

// addTelemetryOptOut copies the host's analytics opt-out into env and reports
// whether the host has one. It never adds the distinct ID.
func addTelemetryOptOut(env map[string]string) bool {
	if !pkgconfig.TelemetryDisabledByEnv() {
		return false
	}
	if os.Getenv(pkgconfig.EnvDisableTelemetry) == pkgconfig.BoolTrue {
		env[pkgconfig.EnvDisableTelemetry] = pkgconfig.BoolTrue
	}
	if pkgconfig.DoNotTrack() {
		env[pkgconfig.EnvDoNotTrack] = "1"
	}
	return true
}

func (r *runner) addWorkspaceEnvVars(env map[string]string) {
	if r.workspaceConfig == nil || r.workspaceConfig.Workspace == nil {
		return
	}
	if r.workspaceConfig.Workspace.ID != "" {
		env[pkgconfig.EnvWorkspaceID] = r.workspaceConfig.Workspace.ID
	}
	if r.workspaceConfig.Workspace.UID != "" {
		env[pkgconfig.EnvWorkspaceUID] = r.workspaceConfig.Workspace.UID
	}
}

func GetStartScript(mergedConfig *config.MergedDevContainerConfig) string {
	statements := []string{
		startScriptEchoStatement,
		startScriptTrapStatement,
		`exec "$@"`,
	}
	statements = append(statements, mergedConfig.Entrypoints...)
	statements = append(statements, DefaultEntrypoint)
	return joinShellStatements(statements...)
}

func usesImageEntrypoint(
	mergedConfig *config.MergedDevContainerConfig,
	imageDetails *config.ImageDetails,
) bool {
	return imageDetails != nil && mergedConfig.OverrideCommand != nil &&
		!*mergedConfig.OverrideCommand &&
		len(imageDetails.Config.Entrypoint)+len(imageDetails.Config.Cmd) > 0
}

func GetContainerEntrypointAndArgs(
	mergedConfig *config.MergedDevContainerConfig,
	imageDetails *config.ImageDetails,
) (string, []string) {
	cmd := []string{
		"-c",
		GetStartScript(mergedConfig),
		"-",
	} // `wait $!` allows for the `trap` to run (synchronous `sleep` would not).
	if usesImageEntrypoint(mergedConfig, imageDetails) {
		cmd = append(cmd, imageDetails.Config.Entrypoint...)
		cmd = append(cmd, imageDetails.Config.Cmd...)
	}
	return shShellPath, cmd
}

func effectiveRemoteUser(merged *config.MergedDevContainerConfig, containerUser string) string {
	if merged.RemoteUser != "" {
		return merged.RemoteUser
	}
	if containerUser != "" {
		return containerUser
	}
	return containerRootUser
}

func (r *runner) applyDriverRecreateRequirement(
	ctx context.Context,
	details *config.ContainerDetails,
	p *resolveParams,
) error {
	if details == nil || p.options.Recreate {
		return nil
	}
	if !r.needsCurrentContainerIdentity() {
		return nil
	}
	merged, err := r.currentContainerIdentity(ctx, details, p)
	if err != nil {
		return err
	}
	containerUser := merged.ContainerUser
	if containerUser == "" {
		containerUser = details.Config.Labels[config.UserLabel]
	}
	remoteUser := effectiveRemoteUser(merged, containerUser)
	if err := r.reusePreflight(ctx, remoteUser); err != nil {
		return err
	}
	return r.scheduleDriverRecreation(details, remoteUser, p)
}

func (r *runner) reusePreflight(ctx context.Context, remoteUser string) error {
	preflight, ok := r.driver.(driver.ReusePreflightDriver)
	if !ok || !preflight.SupportsReusePreflight() {
		return nil
	}
	return preflight.ReusePreflight(ctx, r.id, remoteUser)
}

func (r *runner) scheduleDriverRecreation(
	details *config.ContainerDetails,
	remoteUser string,
	p *resolveParams,
) error {
	required, reason := driver.DriverRequiresRecreate(
		r.driver,
		details,
		remoteUser,
	)
	if !required {
		return nil
	}
	if p.parsedConfig.Config.ContainerID != "" {
		return fmt.Errorf("cannot migrate externally managed container: %s", reason)
	}
	return r.scheduleContainerRecreation(p, reason)
}

func (r *runner) needsCurrentContainerIdentity() bool {
	if _, migration := r.driver.(driver.RecreateRequiredDriver); migration {
		return true
	}
	preflight, ok := r.driver.(driver.ReusePreflightDriver)
	return ok && preflight.SupportsReusePreflight()
}

func (r *runner) currentContainerIdentity(
	ctx context.Context,
	details *config.ContainerDetails,
	p *resolveParams,
) (*config.MergedDevContainerConfig, error) {
	imageMetadata, err := metadata.GetImageMetadataFromContainer(details, p.substitutionContext)
	if err != nil {
		return nil, err
	}
	// Older managed workspaces have a structural signature but no creation marker.
	hasCreationConfig := details.Config.Labels[metadata.CreationConfigLabel] == stringTrue ||
		details.Config.Labels[overlayStructureLabel] != ""
	if hasCreationConfig && len(imageMetadata.Config) > 0 {
		imageMetadata.Config = imageMetadata.Config[:len(imageMetadata.Config)-1]
	}
	imageMetadata.Config = append(
		imageMetadata.Config,
		metadata.DevContainerConfigToImageMetadata(p.parsedConfig.Config),
	)
	return r.mergeContainerMetadata(ctx, imageMetadata, p)
}

func (r *runner) scheduleContainerRecreation(params *resolveParams, reason string) error {
	if params.options.RequireExisting {
		return fmt.Errorf("%w: %s", ErrRequireExistingViolated, reason)
	}
	if driver.DriverRecreateMode(r.driver) == driver.RecreateOnRun {
		return fmt.Errorf(
			"workspace requires recreation because %s; back up VM-local data and rerun with --recreate: "+
				"replacement discards the VM root disk and cannot roll back after removal",
			reason,
		)
	}
	log.Infof("recreating workspace because %s", reason)
	params.options.Recreate = true
	return nil
}
