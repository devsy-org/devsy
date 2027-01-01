package devcontainer

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/agent/delivery"
	"github.com/devsy-org/devsy/internal/agent/tunnelserver"
	"github.com/devsy-org/devsy/internal/compress"
	agentd "github.com/devsy-org/devsy/internal/daemon/agent"
	"github.com/devsy-org/devsy/internal/devcontainer/sshtunnel"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/ide"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/internal/version"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
)

const (
	stringTrue        = "true"
	stringFalse       = "false"
	containerRootUser = "root"

	goosLinux   = "linux"
	goosDarwin  = "darwin"
	goosWindows = "windows"
)

// resolvePullFromInsideContainer: explicit override > "".
func resolvePullFromInsideContainer(opts provider2.CLIOptions, gitRepo string) types.StrBool {
	if opts.PullFromInsideContainerOverride != nil {
		if *opts.PullFromInsideContainerOverride {
			return types.StrBool(stringTrue)
		}
		return types.StrBool(stringFalse)
	}
	return ""
}

type setupContainerParams struct {
	rawConfig           *config.DevContainerConfig
	containerDetails    *config.ContainerDetails
	mergedConfig        *config.MergedDevContainerConfig
	substitutionContext *config.SubstitutionContext
	timeout             time.Duration
	hostWarnings        []string
	secretsEnv          []string
	secretsMount        []string
}

type setupInfo struct {
	result                    *config.Result
	compressed                string
	workspaceConfigCompressed string
}

func (r *runner) setupContainer(
	ctx context.Context,
	params *setupContainerParams,
) (*config.Result, error) {
	if err := status.Run(
		ctx,
		r.reporter,
		status.Operation{Phase: status.PhaseInjectingAgent},
		func(ctx context.Context) error {
			return r.injectAgentIntoContainer(ctx, params.timeout)
		},
	); err != nil {
		return nil, err
	}
	log.Debugf("injected into container")
	defer log.Debugf("done setting up container")

	info, err := r.prepareSetupInfo(params)
	if err != nil {
		return nil, err
	}

	setupCommand := r.buildSetupCommand(
		info.compressed,
		info.workspaceConfigCompressed,
		r.mountedWorkspaceFiles(params),
		nestedVolumes(params),
	)

	return runReportedPhase(
		ctx,
		r.reporter,
		status.PhaseRunningLifecycleHook,
		func(ctx context.Context) (*config.Result, error) {
			return r.executeSetup(
				ctx,
				info.result,
				setupCommand,
				setupSecrets{env: params.secretsEnv, mount: params.secretsMount},
			)
		},
	)
}

func (r *runner) injectAgentIntoContainer(ctx context.Context, timeout time.Duration) error {
	strategy := r.newAgentDelivery()

	if strategy.Phase() == delivery.PhasePostStart {
		return fallbackAgentDelivery(
			func() error { return r.deliverPostStart(ctx, strategy) },
			func() error { return r.legacyInject(ctx, timeout) },
		)
	}

	return r.legacyInject(ctx, timeout)
}

func fallbackAgentDelivery(native, legacy func() error) error {
	nativeErr := native()
	if nativeErr == nil {
		return nil
	}
	log.Warnf("platform-native delivery failed, falling back to legacy inject: %v", nativeErr)
	legacyErr := legacy()
	if legacyErr == nil {
		return nil
	}
	return errors.Join(
		fmt.Errorf("platform-native agent delivery failed: %w", nativeErr),
		fmt.Errorf("legacy agent injection failed: %w", legacyErr),
	)
}

func (r *runner) newAgentDelivery() delivery.AgentDelivery {
	dockerCmd := "docker"
	var dockerEnv []string
	if r.workspaceConfig.Agent.Docker.Path != "" {
		dockerCmd = r.workspaceConfig.Agent.Docker.Path
	}
	runtimeName := docker.DetectRuntime(dockerCmd).Name()
	if configured := r.workspaceConfig.Agent.Docker.Runtime; configured != "" {
		if runtime, err := docker.RuntimeFromName(configured); err == nil {
			runtimeName = runtime.Name()
		}
	}
	for k, v := range r.workspaceConfig.Agent.Docker.Env {
		dockerEnv = append(dockerEnv, k+"="+v)
	}

	execFn := delivery.CommandFunc(r.driver.CommandDevContainer, r.id)

	var argvExec delivery.ArgvExecFunc
	if d, ok := r.driver.(driver.ArgvExecDriver); ok {
		argvExec = func(ctx context.Context, argv []string, streams driver.Streams) error {
			return d.CommandContainerArgv(ctx, r.id, argv, streams)
		}
	}

	return delivery.NewAgentDelivery(delivery.FactoryOptions{
		WorkspaceConfig:            r.workspaceConfig,
		WorkspaceID:                r.id,
		DockerCommand:              dockerCmd,
		Runtime:                    runtimeName,
		DockerEnv:                  dockerEnv,
		IsRemoteDocker:             docker.RemoteDockerHost(dockerEnv),
		HelperImage:                r.workspaceConfig.Agent.Docker.HelperImage,
		ContainerID:                r.id,
		DownloadURL:                r.resolvedAgentDownloadURL(),
		ExecFunc:                   execFn,
		ArgvExec:                   argvExec,
		KubernetesAgentInstallPath: r.workspaceConfig.Agent.Kubernetes.AgentInstallPath,
	})
}

func (r *runner) deliveryArch(ctx context.Context) (string, error) {
	arch, err := r.driver.TargetArchitecture(ctx, r.id)
	if err != nil {
		return "", fmt.Errorf("resolve target architecture: %w", err)
	}
	if arch == "" {
		return "", fmt.Errorf("target architecture is empty")
	}
	return arch, nil
}

func (r *runner) deliverPostStart(ctx context.Context, strategy delivery.AgentDelivery) error {
	opts := delivery.PostStartOptions{
		WorkspaceID: r.id,
		DownloadURL: r.resolvedAgentDownloadURL(),
	}
	if delivery.UsesBinarySource(strategy) {
		mgr, err := agent.NewWorkspaceAgentBinaryManager(opts.DownloadURL)
		if err != nil {
			return fmt.Errorf("create binary source: %w", err)
		}
		arch, err := r.deliveryArch(ctx)
		if err != nil {
			return err
		}
		opts.BinarySource = mgr.AcquireBinary
		opts.Arch = arch
		opts.PreferInContainerDownload = !mgr.HasLocalOverride(arch)
		opts.SkipVersionCheck = mgr.HasPathOverride() ||
			os.Getenv(pkgconfig.EnvAgentURL) != "" ||
			opts.DownloadURL != pkgconfig.DefaultAgentDownloadURL() ||
			version.GetVersion() == version.DevVersion
	}
	if err := strategy.DeliverPostStart(ctx, opts); err != nil {
		return fmt.Errorf("deliver agent (post-start): %w", err)
	}
	return nil
}

// prefetchAgentBinary warms the binary cache while the container builds.
func (r *runner) prefetchAgentBinary(ctx context.Context) {
	if !delivery.UsesBinarySource(r.newAgentDelivery()) {
		return
	}
	arch, err := r.deliveryArch(ctx)
	if err != nil {
		return
	}
	binarySource, err := r.newBinarySource()
	if err != nil {
		return
	}
	rc, err := binarySource(ctx, arch)
	if err != nil {
		return
	}
	defer func() { _ = rc.Close() }()
	_, _ = io.Copy(io.Discard, rc)
}

// resolvedAgentDownloadURL is the base URL used to fetch the agent binary,
// falling back to the default release URL when the workspace has no override.
func (r *runner) resolvedAgentDownloadURL() string {
	if r.agentDownloadURL != "" {
		return r.agentDownloadURL
	}
	return pkgconfig.DefaultAgentDownloadURL()
}

// agentContainerPath is where the agent binary lives inside the container.
// Defaults to pkgconfig.ContainerDevsyHelperLocation; Kubernetes workspaces
// can override it (AGENT_INSTALL_PATH) to a writable path when running
// non-root, since the default requires root to write.
func (r *runner) agentContainerPath() string {
	return r.workspaceConfig.Agent.ContainerInstallPath()
}

func (r *runner) newBinarySource() (delivery.BinarySourceFunc, error) {
	mgr, err := agent.NewWorkspaceAgentBinaryManager(r.resolvedAgentDownloadURL())
	if err != nil {
		return nil, err
	}
	return mgr.AcquireBinary, nil
}

func (r *runner) legacyInject(ctx context.Context, timeout time.Duration) error {
	var runtimeHealthCheck func(context.Context) error
	if helperProvider, ok := r.driver.(driver.DockerHelperProvider); ok {
		runtimeHealthCheck = func(ctx context.Context) error {
			helper, err := helperProvider.DockerHelper()
			if err != nil {
				return err
			}
			return helper.CheckRuntimeHealth(ctx)
		}
	}
	err := agent.InjectAgent(ctx, &agent.InjectOptions{
		Exec: func(ctx context.Context, command string, stdin io.Reader, stdout io.Writer, stderr io.Writer) error {
			return r.driver.CommandDevContainer(ctx, &driver.CommandParams{
				WorkspaceID: r.id,
				User:        containerRootUser,
				Command:     command,
				Stdin:       stdin,
				Stdout:      stdout,
				Stderr:      stderr,
				RawStdout:   true,
			})
		},
		IsLocal:                     false,
		WorkspaceAgent:              true,
		RemoteAgentPath:             r.agentContainerPath(),
		DownloadURL:                 r.resolvedAgentDownloadURL(),
		PreferDownloadFromRemoteUrl: new(false),
		Timeout:                     timeout,
		RuntimeHealthCheck:          runtimeHealthCheck,
	})
	if err != nil {
		return fmt.Errorf("inject agent: %w", err)
	}
	return nil
}

func (r *runner) prepareSetupInfo(params *setupContainerParams) (*setupInfo, error) {
	if params.containerDetails.LifecycleTopologyError != "" {
		return nil, fmt.Errorf(
			"workspace lifecycle topology: %s",
			params.containerDetails.LifecycleTopologyError,
		)
	}
	result := r.buildResult(params)

	compressed, err := r.compressResult(result)
	if err != nil {
		return nil, err
	}

	workspaceConfigCompressed, err := r.compressWorkspaceConfig(
		result.MergedConfig,
		params.containerDetails.Dockerless,
		params.containerDetails.ImageEntrypoint,
	)
	if err != nil {
		return nil, err
	}

	return &setupInfo{
		result:                    result,
		compressed:                compressed,
		workspaceConfigCompressed: workspaceConfigCompressed,
	}, nil
}

func (r *runner) buildResult(params *setupContainerParams) *config.Result {
	result := &config.Result{
		GeneratedBuildArtifacts: r.generatedBuildArtifacts,
		GeneratedBuildContext:   r.generatedBuildContext,
		DevContainerConfigWithPath: &config.DevContainerConfigWithPath{
			Config: params.rawConfig,
			Path:   getRelativeDevContainerJson(params.rawConfig.Origin, r.localWorkspaceFolder),
		},
		MergedConfig: params.mergedConfig,
		SubstitutionContext: config.ResultSubstitutionContext(
			params.substitutionContext,
			params.rawConfig,
		),
		ContainerDetails: params.containerDetails,
		HostWarnings:     params.hostWarnings,
	}

	if r.workspaceConfig.CLIOptions.DefaultUserEnvProbe != "" {
		result.MergedConfig.UserEnvProbe = r.workspaceConfig.CLIOptions.DefaultUserEnvProbe
	}
	if r.workspaceConfig.CLIOptions.ContainerUser != "" {
		result.MergedConfig.ContainerUser = r.workspaceConfig.CLIOptions.ContainerUser
	}
	if r.workspaceConfig.CLIOptions.RemoteUser != "" {
		result.MergedConfig.RemoteUser = r.workspaceConfig.CLIOptions.RemoteUser
	}

	return result
}

func (r *runner) compressResult(result *config.Result) (string, error) {
	marshalled, err := json.Marshal(result)
	if err != nil {
		return "", fmt.Errorf("marshal result: %w", err)
	}
	compressed, err := compress.Compress(string(marshalled))
	if err != nil {
		return "", fmt.Errorf("compress result: %w", err)
	}
	return compressed, nil
}

func idleShutdownAction(merged *config.MergedDevContainerConfig) string {
	if len(merged.DockerComposeFile) > 0 && merged.ShutdownAction != config.ShutdownActionNone {
		return ""
	}
	return merged.ShutdownAction
}

func keepsImageCommand(merged *config.MergedDevContainerConfig) bool {
	return merged.OverrideCommand != nil && !*merged.OverrideCommand
}

func idleStopUnsupported(compose, dockerless, imageEntrypoint bool) string {
	switch {
	case compose:
		return "Docker Compose workspaces"
	case dockerless:
		return "dockerless builds"
	case imageEntrypoint:
		return `"overrideCommand": false`
	}
	return ""
}

func (r *runner) applyIdleStop(
	info *provider2.ContainerWorkspaceInfo,
	mergedConfig *config.MergedDevContainerConfig,
	dockerless, imageEntrypoint bool,
) error {
	d, ok := r.driver.(driver.IdleStopDriver)
	if !ok || !d.StopsWithMainProcess() {
		return nil
	}
	compose := len(mergedConfig.DockerComposeFile) > 0
	timeout, err := r.effectiveContainerTimeout(idleShutdownAction(mergedConfig))
	if err != nil {
		return err
	}
	unsupported := idleStopUnsupported(
		compose, dockerless, imageEntrypoint || keepsImageCommand(mergedConfig),
	)
	if unsupported != "" {
		if timeout > 0 {
			log.Warnf(
				"the inactivity timeout does not apply to %s; "+
					"stop this workspace with: devsy workspace stop",
				unsupported,
			)
		}
		info.ContainerTimeout = ""
		return nil
	}
	info.StopOnIdle = true
	info.ContainerTimeout = agentd.FormatTimeout(timeout)
	return nil
}

func (r *runner) compressWorkspaceConfig(
	mergedConfig *config.MergedDevContainerConfig,
	dockerless, imageEntrypoint bool,
) (string, error) {
	cliOptions := r.workspaceConfig.CLIOptions
	workspaceConfig := &provider2.ContainerWorkspaceInfo{
		IDE:              r.workspaceConfig.Workspace.IDE,
		CLIOptions:       provider2.NewContainerOptions(cliOptions),
		Dockerless:       r.workspaceConfig.Agent.Dockerless,
		ContainerTimeout: r.workspaceConfig.Agent.ContainerTimeout,
		Source:           provider2.NewContainerSource(r.workspaceConfig.Workspace.Source),
		Agent:            provider2.ContainerAgentConfig{Local: r.workspaceConfig.Agent.Local},
		SetupRun:         r.setupRunRef(cliOptions),
	}
	lifecycle, err := r.lifecycleOptions(mergedConfig, dockerless, imageEntrypoint)
	if err != nil {
		return "", err
	}
	if r.managedLifecycle() {
		workspaceConfig.ContainerTimeout = agentd.FormatTimeout(lifecycle.Timeout)
	}
	if err := r.applyIdleStop(
		workspaceConfig,
		mergedConfig,
		dockerless,
		imageEntrypoint,
	); err != nil {
		return "", err
	}
	if lifecycle.Managed {
		workspaceConfig.LifecycleOwner = provider2.ContainerLifecycleOwnerManagedDaemon
	}
	workspaceConfig.PullFromInsideContainer = resolvePullFromInsideContainer(
		r.workspaceConfig.CLIOptions,
		r.workspaceConfig.Workspace.Source.GitRepository,
	)

	workspaceConfigRaw, err := json.Marshal(workspaceConfig)
	if err != nil {
		return "", fmt.Errorf("marshal workspace config: %w", err)
	}
	compressed, err := compress.Compress(string(workspaceConfigRaw))
	if err != nil {
		return "", fmt.Errorf("compress workspace config: %w", err)
	}
	return compressed, nil
}

func (r *runner) buildSetupCommand(
	compressed, workspaceConfigCompressed string,
	files workspaceFiles,
	volumes []string,
) string {
	log.Debugf("setting up container")
	args := []string{
		shellescape.Quote(r.agentContainerPath()),
		"internal",
		"agent",
		"container",
		"setup",
		names.Flag(names.SetupInfo),
		shellescape.Quote(compressed),
		names.Flag(
			names.ContainerWorkspaceInfo,
		),
		shellescape.Quote(workspaceConfigCompressed),
	}

	if r.workspaceConfig.CLIOptions.LifecycleTerminal != nil {
		args = append(args, "--lifecycle-terminal-protocol=1")
	}
	r.addSetupFlags(&args, files, volumes)
	return strings.Join(args, " ")
}

func (r *runner) addSetupFlags(args *[]string, files workspaceFiles, volumes []string) {
	r.addChownFlag(args, files, volumes)
	r.addDriverFlags(args)
	r.addDotfilesFlags(args)
	r.addPrebuildFlag(args)
	r.addDebugFlag(args)
}

func (r *runner) addChownFlag(args *[]string, files workspaceFiles, volumes []string) {
	if shouldChownWorkspace(
		runtime.GOOS,
		r.isPodmanRuntime(),
		r.driverRequiresWorkspaceChown(),
		files,
	) {
		*args = append(*args, names.Flag(names.ChownWorkspace))
		return
	}
	if runtime.GOOS != goosLinux {
		return
	}
	for _, volume := range volumes {
		*args = append(*args, names.Flag(names.ChownVolume), shellescape.Quote(volume))
	}
}

type workspaceFiles bool

const (
	devsyFiles workspaceFiles = false
	userFiles  workspaceFiles = true
)

func shouldChownWorkspace(
	goos string,
	isPodman, driverNeedsChown bool,
	files workspaceFiles,
) bool {
	if goos == goosLinux {
		return driverNeedsChown || files == devsyFiles
	}
	return isPodman || driverNeedsChown
}

var hostUID = os.Getuid

func (r *runner) mountedWorkspaceFiles(params *setupContainerParams) workspaceFiles {
	if hostUID() == 0 || !r.usesLocalFolder() ||
		params.containerDetails == nil || params.substitutionContext == nil {
		return devsyFiles
	}

	folder := params.substitutionContext.ContainerWorkspaceFolder
	mounted := slices.ContainsFunc(
		params.containerDetails.Mounts,
		func(mount config.ContainerMount) bool {
			return mount.Type == mountTypeBind &&
				(pathContains(mount.Destination, folder) || pathContains(folder, mount.Destination))
		},
	)
	if mounted {
		return userFiles
	}
	return devsyFiles
}

func (r *runner) usesLocalFolder() bool {
	workspace := r.workspaceConfig.Workspace
	return workspace != nil && workspace.Source.LocalFolder != "" &&
		workspace.Source.LocalFolder == r.workspaceConfig.ContentFolder
}

func nestedVolumes(params *setupContainerParams) []string {
	if params.containerDetails == nil || params.substitutionContext == nil {
		return nil
	}

	folder := params.substitutionContext.ContainerWorkspaceFolder
	mounts := params.containerDetails.Mounts
	var volumes []string
	for _, mount := range mounts {
		if mount.Type == mountTypeVolume && pathContains(folder, mount.Destination) &&
			insideBind(mounts, mount.Destination) {
			volumes = append(volumes, mount.Destination)
		}
	}
	return volumes
}

func insideBind(mounts []config.ContainerMount, path string) bool {
	return slices.ContainsFunc(mounts, func(mount config.ContainerMount) bool {
		return mount.Type == mountTypeBind && mount.Destination != path &&
			pathContains(mount.Destination, path)
	})
}

func pathContains(parent, child string) bool {
	relative, err := filepath.Rel(parent, child)
	return err == nil && relative != ".." && !strings.HasPrefix(relative, "../")
}

func (r *runner) driverRequiresWorkspaceChown() bool {
	return driver.DriverRequiresWorkspaceChown(r.driver)
}

// isPodmanRuntime reports whether the docker driver is backed by the Podman
// runtime (agent.docker.runtime: podman).
func (r *runner) isPodmanRuntime() bool {
	return strings.EqualFold(r.workspaceConfig.Agent.Docker.Runtime, string(docker.RuntimePodman))
}

func (r *runner) addDriverFlags(args *[]string) {
	if driver.DriverRequiresMountStreaming(r.driver) {
		*args = append(*args, names.Flag(names.StreamMounts))
	}
	if r.workspaceConfig.Agent.InjectGitCredentials != stringFalse {
		*args = append(*args, names.Flag(names.InjectGitCredentials))
	}
}

func (r *runner) addDotfilesFlags(args *[]string) {
	cli := r.workspaceConfig.CLIOptions
	if cli.DotfilesRepo != "" {
		*args = append(
			*args,
			names.Flag(names.DotfilesRepo),
			shellescape.Quote(cli.DotfilesRepo),
		)
	}
	if cli.DotfilesSubmodules {
		*args = append(*args, names.Flag(names.DotfilesSubmodules))
	}
	if cli.DotfilesScript != "" {
		*args = append(
			*args,
			names.Flag(names.DotfilesScript),
			shellescape.Quote(cli.DotfilesScript),
		)
	}
	if cli.DotfilesTargetPath != "" {
		*args = append(
			*args,
			names.Flag(names.DotfilesTargetPath),
			shellescape.Quote(cli.DotfilesTargetPath),
		)
	}
}

func (r *runner) addPrebuildFlag(args *[]string) {
	if r.workspaceConfig.CLIOptions.Prebuild {
		*args = append(*args, names.Flag(names.Prebuild))
	}
}

func (r *runner) addDebugFlag(args *[]string) {
	*args = append(*args, log.ForwardFlagArgs()...)
}

// setupSecrets are the secret env vars and mount paths passed to lifecycle commands.
type setupSecrets struct {
	env, mount []string
}

func (r *runner) executeSetup(
	ctx context.Context,
	result *config.Result,
	setupCommand string,
	secretOpts setupSecrets,
) (*config.Result, error) {
	runSetupServer := r.setupServerFunc(result, secretOpts, tunnelserver.SetupLogOptionsFrom(ctx))

	sshTunnelArgv := r.buildSSHTunnelArgv()
	sshTunnelCmd := shellescape.QuoteCommand(sshTunnelArgv)

	agentInjectFunc := func(
		cancelCtx context.Context,
		sshCmd string,
		sshTunnelStdinReader io.Reader, sshTunnelStdoutWriter io.Writer,
		writer io.WriteCloser,
	) error {
		return r.execSetupSSHServer(
			cancelCtx,
			agent.ExecRequest{
				Command: sshCmd,
				Stdin:   sshTunnelStdinReader,
				Stdout:  sshTunnelStdoutWriter,
				Stderr:  writer,
			},
			agent.ExecStartupWatchdogOptions{},
			sshTunnelArgv...,
		)
	}

	return sshtunnel.ExecuteCommand(ctx, sshtunnel.ExecuteCommandOptions{
		Client:                 nil,
		AddPrivateKeys:         false,
		DisableAgentForwarding: r.workspaceConfig.CLIOptions.DisableSSHAgentForwarding,
		AgentInject:            agentInjectFunc,
		SSHCommand:             sshTunnelCmd,
		Command:                setupCommand,
		TunnelServerFunc:       runSetupServer,
	})
}

func (r *runner) setupServerFunc(
	result *config.Result,
	secretOpts setupSecrets,
	setupLogOptions []tunnelserver.Option,
) sshtunnel.TunnelServerFunc {
	return func(ctx context.Context, stdin io.WriteCloser, stdout io.Reader) (*config.Result, error) {
		options := setupLogOptions
		if req := r.workspaceConfig.CLIOptions.LifecycleTerminal; req != nil {
			options = append(
				options,
				tunnelserver.WithLifecycleTerminalUpstream(r.lifecycleTerminalClient, *req),
			)
		}
		return tunnelserver.RunSetupServer(ctx, tunnelserver.SetupSpec{
			Reader:                 stdout,
			Writer:                 stdin,
			AllowGitCredentials:    r.workspaceConfig.Agent.InjectGitCredentials != stringFalse,
			AllowDockerCredentials: r.workspaceConfig.Agent.InjectDockerCredentials != stringFalse,
			SetupInfo:              result,
			Options: append([]tunnelserver.Option{
				tunnelserver.WithSecrets(
					secretOpts.env,
					secretOpts.mount,
				),
				tunnelserver.WithGitToken(r.workspaceConfig.CLIOptions.GitToken),
				tunnelserver.WithStatusReporter(r.reporter),
			}, options...),
		})
	}
}

func (r *runner) execSetupSSHServer(
	ctx context.Context,
	req agent.ExecRequest,
	watchdogOpts agent.ExecStartupWatchdogOptions,
	argv ...string,
) error {
	onStartupSilence := watchdogOpts.OnStartupSilence
	watchdogOpts.OnStartupSilence = func() {
		if stdin, ok := req.Stdin.(io.Closer); ok {
			_ = stdin.Close()
		}
		if onStartupSilence != nil {
			onStartupSilence()
		}
	}
	return agent.ExecWithStartupWatchdog(
		ctx,
		func(ctx context.Context, req agent.ExecRequest) error {
			if execDriver, ok := r.driver.(driver.ArgvExecDriver); ok && len(argv) > 0 {
				return execDriver.CommandContainerArgv(ctx, r.id, argv, driver.Streams{
					Stdin: req.Stdin, Stdout: req.Stdout, Stderr: req.Stderr,
				})
			}
			return r.driver.CommandDevContainer(ctx, &driver.CommandParams{
				WorkspaceID: r.id,
				User:        containerRootUser,
				Command:     req.Command,
				Stdin:       req.Stdin,
				Stdout:      req.Stdout,
				Stderr:      req.Stderr,
				RawStdout:   true,
			})
		},
		req,
		watchdogOpts,
	)
}

func (r *runner) buildSSHTunnelArgv() []string {
	args := []string{
		r.agentContainerPath(),
		"internal", "ssh-server", names.Flag(names.Stdio),
	}

	if ide.ReusesAuthSock(r.workspaceConfig.Workspace.IDE.Name) {
		args = append(
			args,
			names.Flag(names.ReuseSSHAuthSock),
			r.workspaceConfig.CLIOptions.SSHAuthSockID,
		)
	}
	args = append(args, log.ForwardFlagArgs()...)
	return withOptOutArgv(args)
}

func getRelativeDevContainerJson(origin, localWorkspaceFolder string) string {
	relativePath := strings.TrimPrefix(
		filepath.ToSlash(origin),
		filepath.ToSlash(localWorkspaceFolder),
	)
	return strings.TrimPrefix(relativePath, "/")
}

// setupRunRef describes the run this setup records into, or nil when the CLI
// options name none.
func (r *runner) setupRunRef(cliOptions provider2.CLIOptions) *provider2.SetupRunRef {
	ws := r.workspaceConfig.Workspace
	if cliOptions.SetupRunID == "" || ws == nil {
		return nil
	}

	return &provider2.SetupRunRef{
		RunID:            cliOptions.SetupRunID,
		ParentProducerID: cliOptions.SetupParentProducerID,
		Context:          ws.Context,
		WorkspaceUID:     ws.UID,
		WorkspaceID:      ws.ID,
	}
}
