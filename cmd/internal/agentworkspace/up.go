package agentworkspace

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/agent/tunnel"
	"github.com/devsy-org/devsy/internal/agent/tunnelserver"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/credentials"
	agentdaemon "github.com/devsy-org/devsy/internal/daemon/agent"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/dockercredentials"
	"github.com/devsy-org/devsy/internal/dockerinstall"
	"github.com/devsy-org/devsy/internal/extract"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/homedir"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/trust"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/config"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
)

const (
	docker = "docker"
)

// UpCmd holds the up cmd flags.
type UpCmd struct {
	*flags.GlobalFlags

	WorkspaceInfo             string
	LifecycleTerminalProtocol int
	protocolSet               bool
}

// NewUpCmd creates a new command.
func NewUpCmd(flags *flags.GlobalFlags) *cobra.Command {
	cmd := &UpCmd{
		GlobalFlags: flags,
	}
	upCmd := &cobra.Command{
		Use:   "up",
		Short: "Starts a new devcontainer",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			cmd.protocolSet = cobraCmd.Flags().Changed("lifecycle-terminal-protocol")
			return cmd.Run(cobraCmd.Context())
		},
	}
	cliflags.Add(
		upCmd,
		cliflags.String(&cmd.WorkspaceInfo, names.WorkspaceInfo, "", "The workspace info"),
	)
	upCmd.Flags().
		IntVar(&cmd.LifecycleTerminalProtocol, "lifecycle-terminal-protocol", 0, "Lifecycle terminal protocol version")
	_ = upCmd.MarkFlagRequired(names.WorkspaceInfo)
	return upCmd
}

func (cmd *UpCmd) Run(ctx context.Context) error {
	decoded, _, err := agent.DecodeWorkspaceInfo(cmd.WorkspaceInfo)
	if err != nil {
		return err
	}
	if err := cmd.validateTerminal(decoded.CLIOptions.LifecycleTerminal); err != nil {
		return err
	}
	workspaceInfo, err := cmd.loadWorkspaceInfo(ctx)
	if err != nil {
		return err
	}
	if workspaceInfo == nil {
		return nil
	}

	agent.CreateWorkspaceBusyFile(workspaceInfo.Origin)
	defer agent.DeleteWorkspaceBusyFile(workspaceInfo.Origin)

	cancelCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	tunnelClient, credentialsDir, err := initWorkspace(cancelCtx, initWorkspaceParams{
		workspaceInfo:       workspaceInfo,
		debug:               log.DebugEnabled(),
		shouldInstallDaemon: cmd.shouldInstallDaemon(workspaceInfo),
	})
	defer cmd.cleanupCredentials(credentialsDir)
	if err != nil {
		return cmd.handleInitError(err, workspaceInfo)
	}

	if err := cmd.up(ctx, workspaceInfo, tunnelClient); err != nil {
		return fmt.Errorf("devcontainer up: %w", err)
	}

	return nil
}

func (cmd *UpCmd) validateTerminal(request *provider.LifecycleTerminalRequest) error {
	if cmd.protocolSet != (request != nil) ||
		(cmd.protocolSet && (cmd.LifecycleTerminalProtocol != int(tunnel.LifecycleTerminalProtocolVersion) ||
			request.ProtocolVersion != tunnel.LifecycleTerminalProtocolVersion ||
			int(request.ProtocolVersion) != cmd.LifecycleTerminalProtocol)) {
		return fmt.Errorf("lifecycle terminal protocol and request mismatch")
	}
	return nil
}

func (cmd *UpCmd) loadWorkspaceInfo(ctx context.Context) (*provider.AgentWorkspaceInfo, error) {
	shouldExit, workspaceInfo, err := agent.WriteWorkspaceInfoAndDeleteOld(
		cmd.WorkspaceInfo,
		func(replaced, replacement *provider.AgentWorkspaceInfo) error {
			return deleteWorkspace(ctx, replaced, replacement)
		},
	)
	if err != nil {
		return nil, fmt.Errorf("error parsing workspace info: %w", err)
	}
	if shouldExit {
		return nil, nil
	}
	return workspaceInfo, nil
}

func (cmd *UpCmd) shouldInstallDaemon(workspaceInfo *provider.AgentWorkspaceInfo) bool {
	return !workspaceInfo.CLIOptions.DisableDaemon
}

func (cmd *UpCmd) handleInitError(
	err error,
	workspaceInfo *provider.AgentWorkspaceInfo,
) error {
	if workspaceInfo.WorkspaceWasExisting {
		return err
	}
	preserveContent := false
	if _, existing := errors.AsType[*existingContentPreparationError](err); existing {
		if workspaceInfo.ContentFolder != workspaceInfo.Workspace.Source.LocalFolder {
			return err
		}
		preserveContent = true
	}
	deleteErr := clientimplementation.DeleteWorkspaceFolder(
		clientimplementation.DeleteWorkspaceFolderParams{
			Context:              workspaceInfo.Workspace.Context,
			WorkspaceID:          workspaceInfo.Workspace.ID,
			SSHConfigPath:        workspaceInfo.Workspace.SSHConfigPath,
			SSHConfigIncludePath: workspaceInfo.Workspace.SSHConfigIncludePath,
			PreserveContent:      preserveContent,
		},
	)
	if deleteErr != nil {
		return fmt.Errorf("%s: %w", deleteErr.Error(), err)
	}
	return err
}

func (cmd *UpCmd) cleanupCredentials(credentialsDir string) {
	if credentialsDir != "" {
		_ = os.RemoveAll(credentialsDir)
	}
}

func (cmd *UpCmd) up(
	ctx context.Context,
	workspaceInfo *provider.AgentWorkspaceInfo,
	tunnelClient tunnel.TunnelClient,
) error {
	result, err := tunnelserver.ReportResult(
		ctx,
		tunnelClient,
		func(ctx context.Context) (*config2.Result, error) {
			result, err := cmd.devsyUp(ctx, workspaceInfo, tunnelClient)
			if err != nil {
				failed := &config2.Result{
					Error:             err.Error(),
					RecoveryAvailable: errors.Is(err, clierr.ErrBuildFailedRecoverable),
				}
				if untrusted, ok := errors.AsType[*trust.UntrustedError](err); ok {
					failed.UntrustedSettings = untrusted.Settings
				}
				return failed, err
			}
			// Persist so the daemon, started before the build resolved the
			// config, can read the workspace's shutdownAction on the first up.
			persistResolvedConfig(workspaceInfo, result)
			return result, nil
		},
	)
	if err != nil {
		return err
	}
	// runner.Up can return (result, nil) where result carries a structured
	// Error forwarded from the inner container-setup step. Treat that as a
	// failure so the agent process exits non-zero and the host doesn't try
	// to proceed with a half-populated result.
	if result != nil && result.Error != "" {
		return fmt.Errorf("%s", result.Error)
	}
	return nil
}

func (cmd *UpCmd) devsyUp(
	ctx context.Context,
	workspaceInfo *provider.AgentWorkspaceInfo,
	tunnelClient tunnel.TunnelClient,
) (*config2.Result, error) {
	secretResponse, err := tunnelClient.Secrets(ctx, &tunnel.Empty{})
	if err != nil {
		return nil, fmt.Errorf("fetch workspace secrets: %w", err)
	}
	secretsEnv, secretsMount := splitSecrets(secretResponse.GetSecrets())
	cliOptions := workspaceInfo.CLIOptions
	cliOptions.SecretsEnv = secretsEnv
	cliOptions.SecretsMount = secretsMount
	workspaceInfo.CLIOptions.SecretsEnv = nil
	workspaceInfo.CLIOptions.SecretsMount = nil

	run := startProviderRun(workspaceInfo, append(slices.Clone(secretsEnv), secretsMount...))
	cliOptions.SetupParentProducerID = run.ProducerID()
	hop := tunnelserver.NewSetupLogHop(ctx, tunnelserver.HopOptions{
		Session: run, Upstream: tunnelClient, Receive: true,
	})
	defer hop.Close()
	ctx = tunnelserver.WithSetupLogOptions(run.Context(ctx), hop.Options())

	runner, err := createPinnedRunner(ctx, workspaceInfo)
	if err != nil {
		run.Finish(err, false)
		return nil, err
	}

	reporter := tunnelserver.NewTunnelStatusReporter(ctx, tunnelClient)
	result, err := runner.Up(ctx, devcontainer.UpOptions{
		CLIOptions:              cliOptions,
		LifecycleTerminalClient: tunnelClient,
		RegistryCache:           workspaceInfo.RegistryCache,
	}, workspaceInfo.InjectTimeout, reporter)
	run.Finish(err, false)
	if !hop.Flush(ctx) {
		_ = run.Store.AddCondition(run.RunID, workspacelogs.ConditionInterrupted)
	}

	return result, err
}

func splitSecrets(secrets []*tunnel.Secret) (env, mount []string) {
	for _, secret := range secrets {
		entry := secret.GetName() + "=" + secret.GetValue()
		if secret.GetMount() {
			mount = append(mount, entry)
		} else {
			env = append(env, entry)
		}
	}
	return env, mount
}

func CreateRunner(
	ctx context.Context,
	workspaceInfo *provider.AgentWorkspaceInfo,
) (devcontainer.Runner, error) {
	return devcontainer.NewRunner(
		ctx,
		config.ContainerDevsyHelperLocation,
		config.DefaultAgentDownloadURL(),
		workspaceInfo,
	)
}

func createPinnedRunner(
	ctx context.Context,
	workspaceInfo *provider.AgentWorkspaceInfo,
) (devcontainer.Runner, error) {
	runner, err := CreateRunner(ctx, workspaceInfo)
	if err != nil {
		return nil, err
	}
	pinned, err := agent.PinAttachment(ctx, workspaceInfo, runner.Find)
	if err != nil || !pinned {
		return runner, err
	}
	return CreateRunner(ctx, workspaceInfo)
}

func downloadWorkspaceBinaries(
	ctx context.Context,
	workspaceInfo *provider.AgentWorkspaceInfo,
) error {
	if len(workspaceInfo.Agent.Binaries) == 0 {
		return nil
	}
	binariesDir, err := agent.GetAgentBinariesDir(
		workspaceInfo.Agent.DataPath,
		workspaceInfo.Workspace.Context,
		workspaceInfo.Workspace.ID,
	)
	if err != nil {
		return fmt.Errorf(
			"error getting workspace %s binaries dir: %w",
			workspaceInfo.Workspace.ID,
			err,
		)
	}

	log.Info("Preparing runtime files for this workspace; the provider is already configured")
	_, err = provider.DownloadBinaries(ctx, workspaceInfo.Agent.Binaries, binariesDir)
	if err != nil {
		return fmt.Errorf(
			"error downloading workspace %s binaries: %w",
			workspaceInfo.Workspace.ID,
			err,
		)
	}

	return nil
}

type workspaceInitializer struct {
	workspaceInfo        *provider.AgentWorkspaceInfo
	debug                bool
	shouldInstallDaemon  bool
	tunnelClient         tunnel.TunnelClient
	logger               tunnelserver.Logger
	dockerCredentialsDir string
	gitCredentialsHelper string
	installDocker        func(context.Context) (string, error)
	findDarwinDocker     func() (string, error)
	configureDocker      func(context.Context) error
}

type initWorkspaceParams struct {
	workspaceInfo       *provider.AgentWorkspaceInfo
	debug               bool
	shouldInstallDaemon bool
}

func initWorkspace(
	ctx context.Context,
	params initWorkspaceParams,
) (tunnel.TunnelClient, string, error) {
	init := &workspaceInitializer{
		workspaceInfo:       params.workspaceInfo,
		debug:               params.debug,
		shouldInstallDaemon: params.shouldInstallDaemon,
	}

	if err := init.initialize(ctx); err != nil {
		return nil, init.dockerCredentialsDir, err
	}

	return init.tunnelClient, init.dockerCredentialsDir, nil
}

func (w *workspaceInitializer) initialize(ctx context.Context) error {
	if err := w.validateDockerManagement(); err != nil {
		return err
	}

	if err := w.initializeTunnel(ctx); err != nil {
		return err
	}

	if err := w.prepareWorkspaceLimit(ctx); err != nil {
		return err
	}
	if w.workspaceInfo.CLIOptions.LimitedComposeProject == "" {
		if err := w.setupCredentials(ctx); err != nil {
			log.Warnf("failed to set up docker/git credentials (continuing without them): %v", err)
		}
	}

	dockerErrChan := w.installDockerAsync(ctx)

	if err := w.prepareWorkspaceContent(ctx); err != nil {
		return err
	}

	w.setupDaemonIfNeeded()

	if err := w.waitForDocker(dockerErrChan); err != nil {
		return err
	}

	w.tryConfigureDockerDaemon(ctx)
	return nil
}

func (w *workspaceInitializer) setupDaemonIfNeeded() {
	if w.shouldInstallDaemon {
		if err := installDaemon(w.workspaceInfo); err != nil {
			log.Errorf("install Devsy daemon: %v", err)
		}
	}
}

func (w *workspaceInitializer) tryConfigureDockerDaemon(ctx context.Context) {
	if !w.shouldConfigureDockerDaemon() {
		log.Debug("skipping configuring docker daemon")
		return
	}
	configure := w.configureDocker
	if configure == nil {
		configure = configureDockerDaemon
	}
	if err := configure(ctx); err != nil {
		log.Warn(
			"could not find docker daemon config file, if using the registry cache, " +
				"ensure the daemon is configured with containerd-snapshotter=true, " +
				"more info at https://docs.docker.com/engine/storage/containerd/",
		)
	}
}

func (w *workspaceInitializer) initializeTunnel(ctx context.Context) error {
	client, err := tunnelserver.NewTunnelClient(os.Stdin, os.Stdout)
	if err != nil {
		return fmt.Errorf("error creating tunnel client: %w", err)
	}
	w.tunnelClient = client
	w.logger = tunnelserver.NewTunnelLogger(ctx, w.tunnelClient, w.debug)
	log.Debugf("created logger")

	if _, err := w.tunnelClient.Ping(ctx, &tunnel.Empty{}); err != nil {
		return fmt.Errorf("ping client: %w", err)
	}

	return nil
}

func (w *workspaceInitializer) setupCredentials(ctx context.Context) error {
	dockerCredentialsDir, gitCredentialsHelper, err := configureCredentials(ctx, credentialsConfig{
		workspaceInfo: w.workspaceInfo,
		client:        w.tunnelClient,
	})
	w.dockerCredentialsDir = dockerCredentialsDir
	w.gitCredentialsHelper = gitCredentialsHelper
	return err
}

type dockerInstallResult struct {
	path string
	err  error
}

func (w *workspaceInitializer) installDockerAsync(ctx context.Context) <-chan dockerInstallResult {
	resultChan := make(chan dockerInstallResult, 1)

	go func() {
		if !w.workspaceInfo.Agent.IsDockerDriver() {
			log.Debug("not a docker driver, skipping docker installation")
			resultChan <- dockerInstallResult{}
			return
		}

		dockerPath, err := w.ensureDockerInstalled(ctx)
		resultChan <- dockerInstallResult{path: dockerPath, err: err}
	}()

	return resultChan
}

func (w *workspaceInitializer) ensureDockerInstalled(ctx context.Context) (string, error) {
	dockerCmd := w.getDockerCommand()

	if command.Exists(dockerCmd) {
		log.Debug("docker CLI found")
		return "", nil
	}

	if dockerCmd != docker {
		return findCustomDockerCLI(dockerCmd)
	}

	if runtime.GOOS == "darwin" {
		path, err := w.discoverDarwinDockerCLI()
		if err == nil || !w.isDockerInstallDisabled() {
			return path, err
		}
	}

	if w.isDockerInstallDisabled() {
		return "", fmt.Errorf(
			"docker CLI is unavailable and agent.docker.install is false (executable %q)",
			dockerCmd,
		)
	}

	return w.installMissingDocker(ctx)
}

func findCustomDockerCLI(dockerCmd string) (string, error) {
	path, err := exec.LookPath(dockerCmd)
	if err != nil {
		return "", fmt.Errorf("custom docker path %q not found: %w", dockerCmd, err)
	}
	return path, nil
}

func (w *workspaceInitializer) discoverDarwinDockerCLI() (string, error) {
	find := w.findDarwinDocker
	if find == nil {
		find = findDarwinDockerCLI
	}
	return find()
}

func (w *workspaceInitializer) installMissingDocker(ctx context.Context) (string, error) {
	log.Debug("attempting to install docker")
	install := w.installDocker
	if install == nil {
		install = installDocker
	}
	dockerPath, err := install(ctx)
	log.Debugf("docker installation path=%q, err=%v", dockerPath, err)
	return dockerPath, err
}

// darwinDockerPaths are existing, system-wide locations for the Docker CLI.
var darwinDockerPaths = []string{
	"/usr/local/bin/docker",
	"/opt/homebrew/bin/docker",
	"/Applications/Docker.app/Contents/Resources/bin/docker",
}

func findDarwinDockerCLI() (string, error) {
	homeDir, _ := os.UserHomeDir()
	return findDarwinDockerCLIInPaths(darwinDockerCandidatePaths(homeDir))
}

func darwinDockerCandidatePaths(homeDir string) []string {
	paths := append([]string(nil), darwinDockerPaths...)
	if homeDir != "" {
		paths = append(paths, filepath.Join(homeDir, ".rd", "bin", docker))
	}
	return paths
}

func findDarwinDockerCLIInPaths(paths []string) (string, error) {
	for _, path := range paths {
		if resolved, err := exec.LookPath(path); err == nil {
			log.Debugf("found docker at %s", resolved)
			return resolved, nil
		}
	}
	return "", fmt.Errorf(
		"docker CLI not found; configure DOCKER_PATH or install a supported " +
			"Docker-compatible runtime such as Docker Desktop or Rancher Desktop",
	)
}

func (w *workspaceInitializer) getDockerCommand() string {
	if w.workspaceInfo.Agent.Docker.Path != "" {
		log.Debugf("using custom docker path %s", w.workspaceInfo.Agent.Docker.Path)
		return w.workspaceInfo.Agent.Docker.Path
	}
	return docker
}

func (w *workspaceInitializer) isDockerInstallDisabled() bool {
	if w.workspaceInfo.Agent.Docker.Install == "" {
		return false
	}
	install, err := w.workspaceInfo.Agent.Docker.Install.Bool()
	return err == nil && !install
}

func (w *workspaceInitializer) prepareWorkspaceLimit(ctx context.Context) error {
	project, err := existingComposeLimit(ctx, w.workspaceInfo)
	if err != nil || project == "" {
		return err
	}
	if devcontainer.ChangesLimitedWorkspace(w.workspaceInfo.CLIOptions) {
		return netlimit.ErrLimitedChange
	}
	w.workspaceInfo.CLIOptions.LimitedComposeProject = project
	w.workspaceInfo.CLIOptions.RestrictHostAccess = true
	w.workspaceInfo.CLIOptions.DisableSSHAgentForwarding = true
	return nil
}

func (w *workspaceInitializer) prepareWorkspaceContent(ctx context.Context) error {
	if w.workspaceInfo.CLIOptions.LimitedComposeProject != "" {
		return nil
	}
	return prepareWorkspace(ctx, prepareWorkspaceParams{
		workspaceInfo: w.workspaceInfo,
		client:        w.tunnelClient,
		gitHelper:     w.gitCredentialsHelper,
		logger:        w.logger,
		reporter:      tunnelserver.NewTunnelStatusReporter(ctx, w.tunnelClient),
	})
}

func existingComposeLimit(ctx context.Context, info *provider.AgentWorkspaceInfo) (string, error) {
	if !info.WorkspaceWasExisting && info.CLIOptions.LimitedComposeProject == "" {
		return "", nil
	}
	return devcontainer.DetectLocalComposeLimit(ctx, info)
}

// waitForDocker waits for Docker discovery or installation to complete.
// It replaces an unset path or the provider default with the resolved path while
// preserving an explicitly configured custom Docker path.
func (w *workspaceInitializer) waitForDocker(resultChan <-chan dockerInstallResult) error {
	result := <-resultChan

	dockerPath := w.workspaceInfo.Agent.Docker.Path
	if result.path != "" && (dockerPath == "" || dockerPath == docker) {
		w.workspaceInfo.Agent.Docker.Path = result.path
		log.Debugf("set docker path to %s", result.path)
	}

	if result.err != nil {
		return fmt.Errorf("install docker: %w", result.err)
	}

	return nil
}

func (w *workspaceInitializer) validateDockerManagement() error {
	if _, err := w.workspaceInfo.Agent.Docker.Install.Bool(); err != nil {
		return fmt.Errorf("agent.docker.install: %w", err)
	}
	if _, err := w.workspaceInfo.Agent.Docker.ConfigureDaemon.Bool(); err != nil {
		return fmt.Errorf("agent.docker.configureDaemon: %w", err)
	}
	return nil
}

func (w *workspaceInitializer) shouldConfigureDockerDaemon() bool {
	if !w.workspaceInfo.Agent.IsDockerDriver() {
		return false
	}
	if w.workspaceInfo.Agent.Docker.ConfigureDaemon != "" {
		configure, err := w.workspaceInfo.Agent.Docker.ConfigureDaemon.Bool()
		if err != nil || !configure {
			return false
		}
	}

	local, err := w.workspaceInfo.Agent.Local.Bool()
	if err != nil {
		log.Debugf("failed to parse Local option: %v", err)
		return false
	}
	return !local
}

type prepareWorkspaceParams struct {
	workspaceInfo *provider.AgentWorkspaceInfo
	client        tunnel.TunnelClient
	gitHelper     string
	logger        tunnelserver.Logger
	reporter      status.Reporter
}

// prepareWorkspace initializes the workspace content folder and downloads/prepares the workspace source.
func prepareWorkspace(ctx context.Context, params prepareWorkspaceParams) error {
	folder, err := initContentFolder(ctx, params.workspaceInfo)
	if err != nil {
		return err
	}
	if folder.skipSource && !params.workspaceInfo.CLIOptions.Recreate {
		params.logger.Debugf("workspace exists, skip downloading")
		return nil
	}

	phase := prepareWorkspacePhase(params.workspaceInfo)
	err = prepareWorkspaceWithStatus(ctx, params.reporter, phase, func(ctx context.Context) error {
		return prepareWorkspaceSource(ctx, params, folder.skipSource)
	})
	if err != nil && !folder.existed {
		// An unfinished folder must not make the next attempt skip source preparation.
		if cleanupErr := os.RemoveAll(params.workspaceInfo.ContentFolder); cleanupErr != nil {
			return errors.Join(
				err, fmt.Errorf("remove unfinished workspace content: %w", cleanupErr),
			)
		}
	}
	return err
}

func prepareWorkspacePhase(workspaceInfo *provider.AgentWorkspaceInfo) status.Phase {
	switch {
	case workspaceInfo.CLIOptions.Reset:
		return status.PhaseResettingWorkspace
	case workspaceInfo.CLIOptions.Recreate:
		return status.PhaseRebuildingWorkspace
	}
	return ""
}

func prepareWorkspaceWithStatus(
	ctx context.Context,
	reporter status.Reporter,
	phase status.Phase,
	prepare func(context.Context) error,
) error {
	if phase == "" || reporter == nil {
		return prepare(ctx)
	}

	return status.Run(ctx, reporter, status.Operation{Phase: phase}, prepare)
}

// prepareWorkspaceSource dispatches on the workspace source type (git, local
// folder, image, container, or snapshot).
func prepareWorkspaceSource(ctx context.Context, params prepareWorkspaceParams, exists bool) error {
	source := params.workspaceInfo.Workspace.Source
	switch {
	case source.GitRepository != "":
		return prepareGitWorkspace(ctx, prepareGitWorkspaceParams{
			workspaceInfo: params.workspaceInfo,
			gitHelper:     params.gitHelper,
			exists:        exists,
			logger:        params.logger,
			reporter:      params.reporter,
		})
	case source.LocalFolder != "":
		return prepareLocalWorkspace(ctx, params.workspaceInfo, params.client)
	case source.Image != "":
		params.logger.Debugf("prepare image")
		return prepareImage(params.workspaceInfo.ContentFolder, source.Image)
	case source.Snapshot != "":
		// Nothing to fetch here: the content folder stays empty, and the
		// container's filesystem/volumes are restored from the registry once
		// the container is up (see cmd/internal/agentcontainer/setup.go's
		// Source.Snapshot branch, which calls agentsnapshot.RestoreVolumes).
		params.logger.Debugf("workspace is a snapshot restore, nothing to do")
		return nil
	case source.Container != "":
		params.logger.Debugf("workspace is a container, nothing to do")
		return nil
	default:
		return fmt.Errorf(
			"either workspace repository, image, container or local-folder is required",
		)
	}
}

type prepareGitWorkspaceParams struct {
	workspaceInfo *provider.AgentWorkspaceInfo
	gitHelper     string
	exists        bool
	logger        tunnelserver.Logger
	reporter      status.Reporter
}

func prepareGitWorkspace(ctx context.Context, params prepareGitWorkspaceParams) error {
	if params.workspaceInfo.CLIOptions.Reset {
		return resetGitWorkspace(ctx, params)
	}

	if params.workspaceInfo.CLIOptions.Recreate && !params.workspaceInfo.CLIOptions.Reset &&
		params.exists {
		params.logger.Info(
			"rebuilding without resetting a git based workspace, keeping old content folder",
		)
		return nil
	}

	err := cloneGitWorkspace(ctx, params)
	if err != nil {
		_ = os.Remove(cloneMarkerPath(params.workspaceInfo.ContentFolder))
	}
	return err
}

func resetGitWorkspace(ctx context.Context, params prepareGitWorkspaceParams) error {
	params.logger.Info("resetting git based workspace, replacing old content folder")
	content := params.workspaceInfo.ContentFolder
	previous := beforeResetPath(content)
	if _, err := os.Stat(content); os.IsNotExist(err) {
		return cloneGitWorkspace(ctx, params)
	}
	if err := forceRemoveAll(previous); err != nil {
		return fmt.Errorf("remove files left by an earlier reset: %w", err)
	}
	if err := os.Rename(content, previous); err != nil {
		return fmt.Errorf("set old workspace content aside: %w", err)
	}

	if err := cloneGitWorkspace(ctx, params); err != nil {
		restoreErr := forceRemoveAll(content)
		if restoreErr == nil {
			restoreErr = os.Rename(previous, content)
		}
		if restoreErr != nil {
			return errors.Join(err, fmt.Errorf(
				"restore old workspace content, which is kept in %s: %w", previous, restoreErr,
			))
		}
		_ = os.Remove(cloneMarkerPath(content))
		return fmt.Errorf("reset failed and the workspace files were kept: %w", err)
	}

	if err := forceRemoveAll(previous); err != nil {
		params.logger.Warnf("failed to remove old workspace content %s: %v", previous, err)
	}
	return nil
}

func cloneGitWorkspace(ctx context.Context, params prepareGitWorkspaceParams) error {
	marker := cloneMarkerPath(params.workspaceInfo.ContentFolder)
	if err := os.MkdirAll(filepath.Dir(marker), 0o750); err != nil {
		return fmt.Errorf("prepare clone: %w", err)
	}
	if err := os.WriteFile(marker, nil, 0o600); err != nil {
		return fmt.Errorf("prepare clone: %w", err)
	}

	err := agent.CloneRepositoryForWorkspace(ctx, agent.CloneWorkspaceParams{
		Source:       &params.workspaceInfo.Workspace.Source,
		Agent:        provider.ContainerAgentConfig{Local: params.workspaceInfo.Agent.Local},
		WorkspaceDir: params.workspaceInfo.ContentFolder,
		Helper:       params.gitHelper,
		Git:          params.workspaceInfo.CLIOptions.GitCheckout(),
		Reporter:     params.reporter,
	})
	if err != nil {
		return err
	}
	if err := os.Remove(marker); err != nil {
		return fmt.Errorf("finish clone: %w", err)
	}
	return nil
}

func prepareLocalWorkspace(
	ctx context.Context,
	workspaceInfo *provider.AgentWorkspaceInfo,
	client tunnel.TunnelClient,
) error {
	if workspaceInfo.ContentFolder == workspaceInfo.Workspace.Source.LocalFolder {
		log.Debugf(
			"local folder %s with local provider; skip downloading",
			workspaceInfo.ContentFolder,
		)
		return nil
	}

	log.Debugf("download local folder %s", workspaceInfo.ContentFolder)
	return downloadLocalFolder(ctx, workspaceInfo.ContentFolder, client)
}

func ensureLastDevContainerJson(workspaceInfo *provider.AgentWorkspaceInfo) error {
	filePath := filepath.Join(
		workspaceInfo.ContentFolder,
		filepath.FromSlash(workspaceInfo.LastDevContainerConfig.Path),
	)

	if _, err := os.Stat(filePath); err == nil {
		return nil
	} else if !os.IsNotExist(err) {
		return fmt.Errorf("error stating %s: %w", filePath, err)
	}

	if err := os.MkdirAll(filepath.Dir(filePath), 0o750); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(filePath), err)
	}

	raw, err := json.Marshal(workspaceInfo.LastDevContainerConfig.Config)
	if err != nil {
		return fmt.Errorf("marshal devcontainer.json: %w", err)
	}

	if err := os.WriteFile(filePath, raw, 0o600); err != nil {
		return fmt.Errorf("write %s: %w", filePath, err)
	}

	return nil
}

type credentialsConfig struct {
	workspaceInfo *provider.AgentWorkspaceInfo
	client        tunnel.TunnelClient
}

func configureCredentials(ctx context.Context, cfg credentialsConfig) (string, string, error) {
	if cfg.workspaceInfo.Agent.InjectDockerCredentials != config.BoolTrue &&
		cfg.workspaceInfo.Agent.InjectGitCredentials != config.BoolTrue {
		return "", "", nil
	}

	serverPort, err := credentials.StartCredentialsServer(ctx, cfg.client)
	if err != nil {
		return "", "", err
	}

	binaryPath, err := os.Executable()
	if err != nil {
		return "", "", err
	}

	if cfg.workspaceInfo.Origin == "" {
		return "", "", fmt.Errorf("workspace folder is not set")
	}

	dockerCredentials, err := configureDockerCredentials(cfg, serverPort)
	if err != nil {
		return "", "", err
	}

	gitCredentials := ""
	if cfg.workspaceInfo.Agent.InjectGitCredentials == config.BoolTrue {
		gitCredentials = fmt.Sprintf(
			"!'%s' internal agent git-credentials --port %d",
			binaryPath,
			serverPort,
		)
		_ = os.Setenv(config.EnvGitHelperPort, strconv.Itoa(serverPort))
	}

	return dockerCredentials, gitCredentials, nil
}

// configureDockerCredentials sets up the docker credential helper machine when
// requested, returning the resulting credentials string (empty when disabled).
func configureDockerCredentials(cfg credentialsConfig, serverPort int) (string, error) {
	if cfg.workspaceInfo.Agent.InjectDockerCredentials != config.BoolTrue {
		return "", nil
	}
	return dockercredentials.ConfigureCredentialsMachine(cfg.workspaceInfo.Origin, serverPort)
}

func installDaemon(workspaceInfo *provider.AgentWorkspaceInfo) error {
	if len(workspaceInfo.Agent.Exec.Shutdown) == 0 {
		return nil
	}

	var shutdownAction string
	if workspaceInfo.LastDevContainerConfig != nil &&
		workspaceInfo.LastDevContainerConfig.Config != nil {
		shutdownAction = workspaceInfo.LastDevContainerConfig.Config.ShutdownAction
	}

	log.Debugf("installing Devsy daemon into server")
	location, err := agentdaemon.ResolveStateLocation(agentdaemon.ResolveStateLocationOptions{
		AgentDataPath: workspaceInfo.Agent.DataPath,
		Origin:        workspaceInfo.Origin,
		Context:       workspaceInfo.Workspace.Context,
		WorkspaceID:   workspaceInfo.Workspace.ID,
	})
	if err != nil {
		return fmt.Errorf("resolve daemon state location: %w", err)
	}
	return agentdaemon.InstallDaemon(agentdaemon.InstallOptions{
		StateLocation:     location,
		Interval:          workspaceInfo.CLIOptions.DaemonInterval,
		ShutdownAction:    shutdownAction,
		DiagnosticsReader: agentdaemon.DiagnosticsReaderIdentity(),
	})
}

func persistResolvedConfig(
	workspaceInfo *provider.AgentWorkspaceInfo,
	result *config2.Result,
) {
	if result == nil || result.Error != "" || result.DevContainerConfigWithPath == nil {
		return
	}

	workspaceInfo.LastDevContainerConfig = result.DevContainerConfigWithPath
	if err := agent.PersistAgentWorkspaceInfo(workspaceInfo); err != nil {
		log.Errorf("persist resolved devcontainer config: %v", err)
	}
}

func downloadLocalFolder(
	ctx context.Context,
	workspaceDir string,
	client tunnel.TunnelClient,
) error {
	log.Infof("Upload folder to server")
	stream, err := client.StreamWorkspace(ctx, &tunnel.Empty{})
	if err != nil {
		return fmt.Errorf("read workspace: %w", err)
	}

	return extract.Extract(tunnelserver.NewStreamReader(stream), workspaceDir)
}

func prepareImage(workspaceDir, image string) error {
	devcontainerConfig := []byte(`{
  "image": "` + image + `"
}`)
	return os.WriteFile(
		filepath.Join(workspaceDir, ".devcontainer.json"),
		devcontainerConfig,
		0o600,
	)
}

// installDocker installs Docker and returns the path to the docker binary.
// This function assumes docker does not already exist - the caller should check first.
func installDocker(ctx context.Context) (dockerPath string, err error) {
	writer := log.Writer(log.LevelInfo)
	defer func() { _ = writer.Close() }()
	log.Debug("installing docker")
	return dockerinstall.Install(ctx, writer, writer)
}

func configureDockerDaemon(ctx context.Context) error {
	log.Info("configuring docker daemon")

	if err := mergeDockerDaemonConfig(); err != nil {
		return err
	}

	return reloadDockerDaemon(ctx)
}

func mergeDockerDaemonConfig() error {
	rootlessErr := tryMergeRootlessDockerConfig()
	if rootlessErr == nil {
		return nil
	}

	rootErr := tryMergeRootDockerConfig()
	if rootErr == nil {
		return nil
	}

	return fmt.Errorf(
		"failed to write docker daemon config (rootless: %v, root: %v)",
		rootlessErr,
		rootErr,
	)
}

func tryMergeRootlessDockerConfig() error {
	homeDir, err := homedir.UserHomeDir()
	if err != nil {
		return err
	}

	dockerConfigDir := filepath.Join(homeDir, ".config", docker)
	if _, err := os.Stat(dockerConfigDir); errors.Is(err, os.ErrNotExist) {
		return err
	}

	configPath := filepath.Join(dockerConfigDir, "daemon.json")
	return mergeContainerdSnapshotterConfig(configPath)
}

func tryMergeRootDockerConfig() error {
	return mergeContainerdSnapshotterConfig("/etc/docker/daemon.json")
}

func mergeContainerdSnapshotterConfig(configPath string) error {
	existingConfig, err := readExistingConfig(configPath)
	if err != nil {
		return err
	}

	features := ensureFeaturesMap(existingConfig)
	features["containerd-snapshotter"] = true

	return writeConfig(configPath, existingConfig)
}

func readExistingConfig(configPath string) (map[string]any, error) {
	existingConfig := make(map[string]any)
	// #nosec G304 -- configPath is controlled by the application
	data, err := os.ReadFile(configPath)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("read existing config: %w", err)
	}

	if len(data) > 0 {
		if err := json.Unmarshal(data, &existingConfig); err != nil {
			return nil, fmt.Errorf("parse existing config: %w", err)
		}
	}
	return existingConfig, nil
}

func ensureFeaturesMap(config map[string]any) map[string]any {
	features, ok := config["features"].(map[string]any)
	if !ok {
		features = make(map[string]any)
		config["features"] = features
	}
	return features
}

func writeConfig(configPath string, config map[string]any) error {
	mergedData, err := json.MarshalIndent(config, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal config: %w", err)
	}

	// #nosec G301 -- directory needs to be accessible by docker daemon
	if err := os.MkdirAll(filepath.Dir(configPath), 0o755); err != nil {
		return fmt.Errorf("create config directory: %w", err)
	}

	// #nosec G306 -- daemon.json needs to be readable by docker daemon
	if err := os.WriteFile(configPath, mergedData, 0o644); err != nil {
		return fmt.Errorf("write config: %w", err)
	}

	return nil
}

func reloadDockerDaemon(ctx context.Context) error {
	err := exec.CommandContext(ctx, "pkill", "-HUP", "dockerd").Run()
	if err != nil {
		// pkill returns exit code 1 if no processes matched
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && exitErr.ExitCode() == 1 {
			return nil // No dockerd process found, nothing to reload
		}
		return err
	}
	return nil
}
