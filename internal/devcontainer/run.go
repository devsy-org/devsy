package devcontainer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/devsy-org/devsy/internal/agent/tunnel"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/driver/drivercreate"
	"github.com/devsy-org/devsy/internal/language"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/internal/wslg"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/encoding"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

// Runner drives the lifecycle of a single workspace's dev container.
type Runner interface {
	Up(
		ctx context.Context,
		options UpOptions,
		timeout time.Duration,
		reporter status.Reporter,
	) (*config.Result, error)
	Build(ctx context.Context, options provider.BuildOptions) (string, error)
	Find(ctx context.Context) (*config.ContainerDetails, error)
	Command(ctx context.Context, params CommandParams) error
	Stop(ctx context.Context) error
	Delete(ctx context.Context, options DeleteOptions) error
	Logs(ctx context.Context, writer io.Writer) error
}

type DeleteOptions struct {
	RemoveVolumes bool
}

// CommandParams groups the inputs for running a command inside the dev container.
type CommandParams struct {
	User    string
	Command string
	Stdin   io.Reader
	Stdout  io.Writer
	Stderr  io.Writer
	// RawStdout keeps binary protocols out of text redaction and its suffix buffer.
	RawStdout bool
	// RequireRunning makes the call exec-only: it never starts or unpauses the
	// workload and fails when the runtime cannot guarantee that.
	RequireRunning bool
}

// ErrRequireExistingViolated is returned by an Up with RequireExisting that
// would have created or recreated the container.
var ErrRequireExistingViolated = errors.New("the container must be resumed, not created")

// ErrRequireRunningUnsupported is returned when the runtime cannot enforce an
// exec-only call.
var ErrRequireRunningUnsupported = errors.New("runtime does not support exec-only commands")

// UpOptions configures a single Up invocation.
type UpOptions struct {
	provider.CLIOptions
	LifecycleTerminalClient tunnel.TunnelClient `json:"-"`

	// NoBuild is set by the container tunnel to force pre-built images; it is
	// distinct from the embedded CLIOptions.NoBuild used by the build command.
	NoBuild bool
	// RequireExisting makes Up fail instead of creating or recreating the
	// container, so a caller that may only resume gets an error.
	RequireExisting bool
	// RegistryCache is sourced from AgentWorkspaceInfo.RegistryCache (a provider
	// context option), not from CLIOptions, so it is a separate field.
	RegistryCache string
}

// toBuildOptions derives the BuildOptions for an up-triggered build, carrying
// the embedded CLIOptions and applying the up-specific overrides.
func (o UpOptions) toBuildOptions() provider.BuildOptions {
	return provider.BuildOptions{
		CLIOptions:    o.CLIOptions,
		RegistryCache: o.RegistryCache,
		NoBuild:       o.NoBuild,
	}
}

// runContainerParams groups the inputs shared by the container dispatch methods.
type runContainerParams struct {
	parsedConfig        *config.SubstitutedConfig
	substitutionContext *config.SubstitutionContext
	options             UpOptions
	timeout             time.Duration
}

type runner struct {
	driver       driver.Driver
	imageBackend driver.ImageBackend

	workspaceConfig  *provider.AgentWorkspaceInfo
	agentPath        string
	agentDownloadURL string

	localWorkspaceFolder    string
	generatedBuildArtifacts []config.GeneratedBuildArtifact
	generatedBuildContext   string

	id       string
	idLabels []string

	recovering        bool
	overlayExisting   *config.ContainerDetails
	imageDetails      *config.ImageDetails
	imageDetailsImage string

	lifecycleTerminalClient tunnel.TunnelClient
	reporter                status.Reporter
	wslgSnapshot            *wslg.Snapshot
}

func NewRunner(
	ctx context.Context,
	agentPath, agentDownloadURL string,
	workspaceConfig *provider.AgentWorkspaceInfo,
) (Runner, error) {
	bundle, err := drivercreate.New(ctx, workspaceConfig)
	if err != nil {
		return nil, err
	}

	preflightOpts := driver.PreflightOptions{
		DisableAutoStart: workspaceConfig.CLIOptions.NoAutoStart || driver.AutoStartDisabledByEnv(),
	}
	if err := driver.DriverPreflight(ctx, bundle.Runtime, preflightOpts); err != nil {
		return nil, err
	}

	return &runner{
		driver:               bundle.Runtime,
		imageBackend:         bundle.Images,
		agentPath:            agentPath,
		agentDownloadURL:     agentDownloadURL,
		localWorkspaceFolder: workspaceConfig.ContentFolder,
		id:                   GetRunnerIDFromWorkspace(workspaceConfig.Workspace),
		idLabels:             workspaceConfig.CLIOptions.IDLabels,
		workspaceConfig:      workspaceConfig,
		reporter:             status.Nop(),
	}, nil
}

func GetRunnerIDFromWorkspace(workspace *provider.Workspace) string {
	if encoding.IsLegacyUID(workspace.UID) {
		return workspace.ID
	}
	return workspace.UID
}

func (r *runner) Up(
	ctx context.Context,
	options UpOptions,
	timeout time.Duration,
	reporter status.Reporter,
) (*config.Result, error) {
	if err := validateUpRequest(r, options); err != nil {
		return nil, err
	}
	r.lifecycleTerminalClient = options.LifecycleTerminalClient
	defer func() { r.lifecycleTerminalClient = nil }()
	r.imageDetails = nil
	r.imageDetailsImage = ""
	if reporter == nil {
		reporter = status.Nop()
	}
	r.reporter = reporter
	details, limited, err := r.findLimitedCompose(ctx, options.LimitedComposeProject)
	if err != nil {
		return nil, err
	}
	if limited.Name() != "" {
		return r.runLimitedCompose(
			ctx,
			&runContainerParams{options: options, timeout: timeout},
			details,
			limited,
		)
	}
	if details != nil && netlimit.HasLimitNetwork(details) {
		if ChangesLimitedWorkspace(options.CLIOptions) {
			return nil, netlimit.ErrLimitedChange
		}
		options.RestrictHostAccess = true
	}
	return r.up(ctx, options, timeout, reporter)
}

func (r *runner) Command(ctx context.Context, params CommandParams) error {
	if params.RequireRunning && !driver.DriverSupportsRequireRunning(r.driver) {
		return ErrRequireRunningUnsupported
	}

	return r.driver.CommandDevContainer(ctx, &driver.CommandParams{
		WorkspaceID:    r.id,
		User:           params.User,
		Command:        withOptOutShell(params.Command),
		Stdin:          params.Stdin,
		Stdout:         params.Stdout,
		Stderr:         params.Stderr,
		RawStdout:      params.RawStdout,
		RequireRunning: params.RequireRunning,
	})
}

func (r *runner) Find(ctx context.Context) (*config.ContainerDetails, error) {
	containerDetails, err := r.driver.FindDevContainer(ctx, r.id)
	if err != nil {
		return nil, fmt.Errorf("find dev container: %w", err)
	}

	return containerDetails, nil
}

func (r *runner) Logs(ctx context.Context, writer io.Writer) error {
	return r.driver.GetDevContainerLogs(ctx, r.id, writer, writer)
}

func (r *runner) up(
	ctx context.Context,
	options UpOptions,
	timeout time.Duration,
	reporter status.Reporter,
) (*config.Result, error) {
	if err := r.checkExtendsScope(options); err != nil {
		return nil, err
	}
	if err := r.prepareWSLg(ctx, options.CLIOptions); err != nil {
		return nil, err
	}
	defer func() { r.wslgSnapshot = nil }()
	selectionWarning := r.compatibilitySelectionWarning(
		r.effectiveDevContainerSelection(options.CLIOptions),
	)

	log.Debugf(
		"Up devcontainer for workspace %q with timeout %s",
		r.workspaceConfig.Workspace.ID,
		timeout,
	)

	substitutedConfig, substitutionContext, err := r.resolveUpConfig(ctx, reporter, options)
	if err != nil {
		return nil, err
	}
	defer cleanupBuildInformation(substitutedConfig.Config)
	params := &runContainerParams{
		parsedConfig:        substitutedConfig,
		substitutionContext: substitutionContext,
		options:             options,
		timeout:             timeout,
	}
	return r.upResolved(ctx, params, selectionWarning)
}

func (r *runner) upResolved(
	ctx context.Context,
	params *runContainerParams,
	selectionWarning string,
) (*config.Result, error) {
	options := params.options
	substitutedConfig, substitutionContext := params.parsedConfig, params.substitutionContext
	defaultSelection := overlayConfigKind(substitutedConfig.Config) == overlayDefaultSelection
	if err := r.checkRestrictedConfig(
		substitutedConfig, options, substitutionContext.DevContainerID,
	); err != nil {
		return nil, err
	}
	if err := r.checkConfigTrust(
		options.HostTrust, substitutedConfig, substitutionContext.DevContainerID,
	); err != nil {
		return nil, err
	}
	if options.TrustCheckOnly {
		return &config.Result{}, nil
	}
	if err := r.checkSelectionBeforeInitialize(
		ctx,
		substitutedConfig,
		options,
		defaultSelection,
	); err != nil {
		return nil, err
	}
	if err := r.runInitializePhase(ctx, r.reporter, substitutedConfig, options); err != nil {
		return nil, err
	}
	if err := r.afterInitialize(ctx, substitutedConfig, options, defaultSelection); err != nil {
		return nil, err
	}
	return r.runContainerWithStatus(ctx, params, selectionWarning)
}

func validateUpRequest(r *runner, options UpOptions) error {
	if err := pkgconfig.ValidateUserLabels(r.workspaceConfig.CLIOptions.IDLabels); err != nil {
		return err
	}
	if r.workspaceConfig.CLIOptions.LifecycleTerminal != nil &&
		options.LifecycleTerminalClient == nil {
		return fmt.Errorf("lifecycle terminal request requires a lifecycle terminal client")
	}
	return nil
}

func (r *runner) runContainerWithStatus(
	ctx context.Context,
	params *runContainerParams,
	selectionWarning string,
) (*config.Result, error) {
	stop := r.prefetchImage(ctx, params.parsedConfig.Config)
	defer stop()
	result, err := runReportedPhase(
		ctx,
		r.reporter,
		status.PhasePreparingDevContainer,
		func(ctx context.Context) (*config.Result, error) {
			return r.dispatchByConfigKind(ctx, params.parsedConfig, params)
		},
	)
	r.annotateUpResult(result, selectionWarning)
	return result, err
}

func (r *runner) annotateUpResult(result *config.Result, selectionWarning string) {
	if result == nil {
		return
	}
	result.RecoveryContainer = r.recovering
	if selectionWarning != "" {
		result.HostWarnings = append(result.HostWarnings, selectionWarning)
	}
}

func (r *runner) checkSelectionBeforeInitialize(
	ctx context.Context,
	substitutedConfig *config.SubstitutedConfig,
	options UpOptions,
	defaultSelection bool,
) error {
	if !defaultSelection {
		return r.checkOverlayRecreation(ctx, substitutedConfig, options)
	}
	return r.checkWSLgReuseBeforeInitialize(ctx, substitutedConfig.Config, options)
}

func (r *runner) afterInitialize(
	ctx context.Context,
	substitutedConfig *config.SubstitutedConfig,
	options UpOptions,
	defaultSelection bool,
) error {
	if err := r.prepareImageDetails(substitutedConfig, options, defaultSelection); err != nil {
		return err
	}
	if defaultSelection {
		// Detection follows initialization so the hook can generate project files.
		if err := r.resolveDefaultContainerConfig(substitutedConfig.Config, options); err != nil {
			return err
		}
		if err := r.checkOverlayRecreation(ctx, substitutedConfig, options); err != nil {
			return err
		}
	}
	return r.validateOverlayUpAssets(ctx, substitutedConfig, options)
}

// runInitializePhase skips initializeCommand in recovery mode, so a failing
// host hook cannot block the recovery container.
func (r *runner) runInitializePhase(
	ctx context.Context,
	reporter status.Reporter,
	substitutedConfig *config.SubstitutedConfig,
	options UpOptions,
) error {
	switch {
	case options.Recovery:
		status.Skip(reporter, status.PhaseInitializeCommand, "recovery mode")
		recordInitializeSkipped(ctx, "recovery_excluded")
		return nil
	default:
		return status.Run(
			ctx,
			reporter,
			status.Operation{Phase: status.PhaseInitializeCommand},
			func(ctx context.Context) error {
				if err := r.runInitializeCommand(
					ctx,
					substitutedConfig.Config,
					options,
				); err != nil {
					return clierr.Recoverable(fmt.Errorf("initialize command: %w", err))
				}
				return nil
			},
		)
	}
}

func (r *runner) resolveUpConfig(
	ctx context.Context,
	reporter status.Reporter,
	options UpOptions,
) (*config.SubstitutedConfig, *config.SubstitutionContext, error) {
	var substitutedConfig *config.SubstitutedConfig
	var substitutionContext *config.SubstitutionContext
	err := status.Run(
		ctx,
		reporter,
		status.Operation{Phase: status.PhaseResolvingConfig},
		func(ctx context.Context) error {
			var resolveErr error
			substitutedConfig, substitutionContext, resolveErr = r.getSubstitutedConfigWithContext(
				ctx,
				options.CLIOptions,
			)
			return resolveErr
		},
	)
	if err != nil {
		return nil, nil, err
	}
	return substitutedConfig, substitutionContext, nil
}

// dispatchByConfigKind routes to the container implementation for the config's
// kind (image/Dockerfile, compose, or default/auto-detected).
func (r *runner) dispatchByConfigKind(
	ctx context.Context,
	substitutedConfig *config.SubstitutedConfig,
	params *runContainerParams,
) (*config.Result, error) {
	switch {
	case isDockerFileConfig(substitutedConfig.Config),
		substitutedConfig.Config.Image != "",
		substitutedConfig.Config.ContainerID != "":
		return r.runSingleContainer(ctx, params)
	case isDockerComposeConfig(substitutedConfig.Config):
		if params.options.Recovery {
			log.Warn(
				"recovery mode is not supported for docker-compose dev containers; proceeding without it",
			)
		}
		return r.runDockerCompose(ctx, params)
	default:
		return r.runDefaultContainer(ctx, params)
	}
}

// recordInitializeSkipped keeps the reason the host-side initializeCommand did
// not run in the retained setup history.
func recordInitializeSkipped(ctx context.Context, reason string) {
	rec := workspacelogs.RecorderFrom(ctx)
	if rec == nil {
		return
	}
	rec.Invocation(workspacelogs.Invocation{
		ID:     workspacelogs.NewID(),
		Phase:  "lifecycle",
		Hook:   "initializeCommand",
		State:  workspacelogs.InvocationSkipped,
		Reason: reason,
	})
}

// runInitializeCommand runs the host-side initializeCommand hook.
func (r *runner) runInitializeCommand(
	ctx context.Context,
	conf *config.DevContainerConfig,
	options UpOptions,
) error {
	return runInitializeCommand(ctx, r.localWorkspaceFolder, conf, options.InitEnv)
}

// runDefaultContainer handles configs missing image/dockerfile/compose by
// selecting a fallback image or auto-detecting the project language, then
// delegating to the single-container path.
func (r *runner) runDefaultContainer(
	ctx context.Context,
	params *runContainerParams,
) (*config.Result, error) {
	if err := r.resolveDefaultContainerConfig(
		params.parsedConfig.Config,
		params.options,
	); err != nil {
		return nil, err
	}
	return r.runSingleContainer(ctx, params)
}

func (r *runner) resolveDefaultContainerConfig(
	conf *config.DevContainerConfig,
	options UpOptions,
) error {
	if overlayConfigKind(conf) != overlayDefaultSelection {
		return nil
	}

	const missingProps = "dev container config is missing one of " +
		"\"image\", \"dockerFile\" or \"dockerComposeFile\" properties"

	if fallback := options.FallbackImage; fallback != "" {
		log.Warnf("%s, using fallback image %q", missingProps, fallback)
		conf.ImageContainer = config.ImageContainer{Image: fallback}
		return nil
	}

	log.Warn(missingProps + ", defaulting to auto-detection")

	lang, err := language.DetectLanguage(r.localWorkspaceFolder)
	if err != nil || language.MapConfig[lang] == nil {
		return fmt.Errorf("could not detect project language and %s", missingProps)
	}
	conf.ImageContainer = language.MapConfig[lang].ImageContainer

	return nil
}

func isDockerFileConfig(config *config.DevContainerConfig) bool {
	return config.GetDockerfile() != ""
}
