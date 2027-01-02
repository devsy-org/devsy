package up

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/activity"
	"github.com/devsy-org/devsy/internal/agent/tunnel"
	"github.com/devsy-org/devsy/internal/agent/tunnelserver"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/ide"
	"github.com/devsy-org/devsy/internal/ide/opener"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/internal/secrets"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/task"
	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/devsy-org/devsy/internal/terminal"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// UpCmd holds the up cmd flags.
type UpCmd struct {
	provider2.CLIOptions
	*flags.GlobalFlags

	Desktop       bool
	secretOptions *secrets.StoreOptions

	Machine string

	Branch   string
	worktree *provider2.WorkspaceWorktree

	ProviderOptions []string
	MachineProfile  string
	ExpiresAfter    time.Duration
	Isolation       string
	AllowImages     []string
	OnExpiry        string

	FromSnapshot string // snapshot ref to restore from, e.g. ghcr.io/acme/s:my-ws-20260731150405-abcxyz

	DisplayName  string
	SSHHostAlias string

	Trust        bool
	RequireTrust bool

	createOnly       bool
	createdWorkspace bool
	trustRefused     bool

	ConfigureSSH       bool
	GPGAgentForwarding bool
	SSHTunnelMode      bool
	IDELaunch          opener.IDELaunchMode
	Reconfigure        bool

	SSHConfigPath      string
	SecretsFile        string
	FeatureSecretsFile string
	WorkspaceFolder    string

	DotfilesSource        string
	DotfilesScript        string
	DotfilesTargetPath    string
	DotfilesScriptEnv     []string // Key=Value to pass to install script
	DotfilesScriptEnvFile []string // Paths to files containing Key=Value pairs to pass to install script

	// Read via Changed() so unset is distinguishable from explicit false.
	pullFromInsideContainerFlag bool
	// See cmd.runDetached.
	Detach               bool
	InteractivePostStart bool
	// Set only on the detached child re-exec.
	taskID     string
	workerTask *task.Task
	// Out receives result/error JSON envelopes; nil falls back to os.Stdout.
	Out io.Writer
	// Set at the start of Run; nil until then.
	statusReporter status.Reporter
	// setupHop mirrors retained setup history into this process's store.
	setupHop *tunnelserver.SetupLogHop

	// resolveWorkspace overrides workspace.Resolve; nil falls back to workspace.Resolve.
	resolveWorkspace func(
		ctx context.Context,
		devsyConfig *config.Config,
		params workspace.ResolveParams,
	) (client2.BaseWorkspaceClient, error)
}

// Options is the structured input form of the up command.
type Options struct {
	Source           string // git URL, local path, image, or workspace name
	Name             string // explicit workspace ID override
	Provider         string // provider name override
	IDE              string // ide name; "none" to skip launching
	DevcontainerPath string // path to devcontainer.json, relative to project
	// DevContainerSource overrides devcontainer discovery (e.g. "image:<ref>"),
	// used by snapshot restore to run the committed image directly.
	DevContainerSource string
	// RunArgs are extra `docker run` arguments to apply when DevContainerSource
	// suppresses the project devcontainer.json, so runArgs it would have set
	// (e.g. --add-host) still take effect. Used by snapshot restore to replay
	// the original devcontainer.json's runArgs.
	RunArgs []string
	// ContainerEnv are extra container environment variables to apply under
	// the same suppressed-discovery circumstances as RunArgs. Used by
	// snapshot restore to replay the original devcontainer.json's containerEnv.
	ContainerEnv map[string]string
	// RemoteUser is the remoteUser to replay under the same
	// suppressed-discovery circumstances as RunArgs. Used by snapshot restore.
	RemoteUser     string
	MachineProfile string
	ExpiresAfter   time.Duration
	OnExpiry       string
	RequireTrust   bool
}

type HeadlessOptions struct {
	GlobalFlags        *flags.GlobalFlags
	DevsyConfig        *config.Config
	CLIOptions         provider2.CLIOptions
	Reporter           status.Reporter
	ProviderOptions    []string
	SecretsFile        string
	FeatureSecretsFile string
}

func RunHeadless(
	ctx context.Context,
	client client2.BaseWorkspaceClient,
	opts HeadlessOptions,
) (*config2.Result, error) {
	if opts.CLIOptions.LifecycleTerminal != nil {
		return nil, fmt.Errorf(
			"interactive lifecycle terminals are not supported by headless execution",
		)
	}
	gCopy := *opts.GlobalFlags
	cmd := &UpCmd{
		GlobalFlags:        &gCopy,
		CLIOptions:         opts.CLIOptions,
		ProviderOptions:    opts.ProviderOptions,
		SecretsFile:        opts.SecretsFile,
		FeatureSecretsFile: opts.FeatureSecretsFile,
		ConfigureSSH:       false,
		IDELaunch:          opener.LaunchSkip,
		Out:                io.Discard,
	}
	cmd.IDE = string(config.IDENone)
	if err := cmd.validate(); err != nil {
		return nil, err
	}
	if err := cmd.prepareHeadlessSecrets(ctx, opts.DevsyConfig, client); err != nil {
		return nil, err
	}
	cmd.prepareWorkspace(client)
	cmd.statusReporter = opts.Reporter

	wctx, err := cmd.executeDevsyUp(ctx, opts.DevsyConfig, client)
	if err != nil {
		return nil, err
	}
	if wctx == nil {
		return nil, fmt.Errorf("up returned no workspace context")
	}
	return wctx.result, nil
}

// RunFromOptions runs the up logic without cobra. Callers own ctx cancellation;
// WithSignals is intentionally skipped.
func RunFromOptions(ctx context.Context, g *flags.GlobalFlags, opts Options) error {
	cmd := buildUpCmd(g, opts)
	if err := cmd.validate(); err != nil {
		return err
	}
	// Read from the copy in cmd.GlobalFlags so opts.Provider overrides take effect.
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return fmt.Errorf("load devsy config: %w", err)
	}
	cmd.applyConfig(devsyConfig)

	if cmd.Provider == "" && devsyConfig.Current().DefaultProvider == "" {
		return fmt.Errorf("no provider specified and no default provider configured for context %q",
			cmd.Context)
	}

	return cmd.resolveAndRun(ctx, devsyConfig, []string{opts.Source})
}

func recordWorkspaceGauge(ctx context.Context, devsyConfig *config.Config) {
	count, err := workspace.CountLocalWorkspaces(devsyConfig.DefaultContext)
	if err != nil {
		log.Debugf("skipping workspace count gauge: %v", err)
		return
	}
	telemetry.FromContext(ctx).RecordWorkspaceGauge(count)
}

func isExplicitSource(source string) bool {
	if after, ok := strings.CutPrefix(source, provider2.WorkspaceSourceGit); ok {
		return !strings.HasPrefix(after, "//")
	}
	return provider2.ParseWorkspaceSource(source) != nil
}

func buildUpCmd(g *flags.GlobalFlags, opts Options) *UpCmd {
	ide := opts.IDE
	if ide == "" {
		ide = "none"
	}
	// Shallow-copy so per-call overrides don't mutate the caller's flags.
	gCopy := *g
	if gCopy.ResultFormat == "" {
		gCopy.ResultFormat = "plain"
	}
	if opts.Provider != "" {
		gCopy.Provider = opts.Provider
	}
	cmd := &UpCmd{
		GlobalFlags: &gCopy,
		Out:         io.Discard, // any callers wanting envelopes can set this themselves.
	}
	cmd.IDE = ide
	if isExplicitSource(opts.Source) {
		cmd.Source = opts.Source
	}
	cmd.DevContainerPath = opts.DevcontainerPath
	cmd.DevContainerSource = opts.DevContainerSource
	cmd.RequireTrust = opts.RequireTrust
	cmd.RunArgs = opts.RunArgs
	cmd.ContainerEnv = opts.ContainerEnv
	cmd.RemoteUser = opts.RemoteUser
	cmd.MachineProfile = opts.MachineProfile
	cmd.ExpiresAfter = opts.ExpiresAfter
	cmd.OnExpiry = opts.OnExpiry
	if opts.Name != "" {
		cmd.ID = opts.Name
	}
	return cmd
}

// NewUpCmd creates a new up command.
func NewUpCmd(f *flags.GlobalFlags) *cobra.Command {
	cmd := &UpCmd{GlobalFlags: f}
	upCmd := &cobra.Command{
		Use:   "up [flags] [workspace-path|workspace-name]",
		Short: "Start a workspace",
		RunE:  cmd.execute,
	}
	cmd.registerFlags(upCmd)
	upCmd.MarkFlagsMutuallyExclusive(names.NoLockfile, names.FrozenLockfile)
	return upCmd
}

// Run runs the command logic.
func (cmd *UpCmd) Run(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
	args []string,
) (retErr error) {
	if cmd.workerTask == nil && cmd.taskID != "" {
		t, err := cmd.openTask()
		if err != nil {
			return err
		}
		cmd.workerTask = t
		defer func() {
			retErr = finalizeWorkerTask(t, retErr)
			cmd.workerTask = nil
		}()
	}
	return cmd.runWorkspace(ctx, devsyConfig, client)
}

func (cmd *UpCmd) resolveAndRun(
	ctx context.Context,
	devsyConfig *config.Config,
	args []string,
) error {
	client, err := cmd.prepareClient(ctx, devsyConfig, args)
	if err != nil {
		return fmt.Errorf("prepare workspace client: %w", err)
	}
	if err := cmd.checkExtraDevContainerProvider(client); err != nil {
		return err
	}
	telemetry.FromContext(ctx).SetClient(client)
	if err := cmd.Run(ctx, devsyConfig, client, args); err != nil {
		return err
	}
	recordWorkspaceGauge(ctx, devsyConfig)
	cmd.cleanMergedBranches(ctx, devsyConfig, client.Workspace())
	return nil
}

func (cmd *UpCmd) prepareHeadlessSecrets(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	if err := cmd.prepareBootstrapForHeadless(ctx, devsyConfig, client); err != nil {
		return err
	}
	return cmd.prepareResolvedWorkspaceSecrets(ctx, devsyConfig, client)
}

func (cmd *UpCmd) prepareBootstrapForHeadless(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	cfg := client.WorkspaceConfig()
	if cfg == nil {
		return nil
	}
	return cmd.prepareBootstrapGitToken(ctx, devsyConfig, &cfg.Source)
}

func (cmd *UpCmd) runWorkspace(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) error {
	if err := cmd.validateInteractiveRoute(client); err != nil {
		return err
	}
	cmd.LifecycleTerminal = nil
	cmd.prepareWorkspace(client)

	emitJSON, out, err := cmd.configureRun(client.Workspace())
	if err != nil {
		return err
	}

	if err := cmd.prepareLifecycleTerminal(client); err != nil {
		return err
	}
	t, err := cmd.setUpTask(client, emitJSON, out)
	if err != nil {
		return err
	}

	wctx, err := cmd.executeDevsyUp(ctx, devsyConfig, client)
	if err != nil {
		return reportErr(err, emitJSON, out)
	}
	if wctx == nil || cmd.Prebuild {
		return cmd.finishWithoutWorkspace(ctx, t, emitJSON, out)
	}

	return cmd.completeUp(ctx, t, &finalizeUpArgs{
		devsyConfig: devsyConfig,
		client:      client,
		wctx:        wctx,
		emitJSON:    emitJSON,
		out:         out,
	})
}

func (cmd *UpCmd) completeUp(ctx context.Context, t *task.Task, args *finalizeUpArgs) error {
	if err := cmd.finalizeUp(ctx, args); err != nil {
		return err
	}
	return succeedTask(t, args.wctx.result)
}

func (cmd *UpCmd) prepareLifecycleTerminal(client client2.BaseWorkspaceClient) error {
	if !cmd.InteractivePostStart {
		return nil
	}
	return cmd.createLifecycleTerminalRequest(client)
}

func (cmd *UpCmd) createLifecycleTerminalRequest(client client2.BaseWorkspaceClient) error {
	workspace := client.WorkspaceConfig()
	if workspace == nil || workspace.UID == "" {
		return fmt.Errorf("--interactive-post-start requires a resolved workspace UID")
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return fmt.Errorf("create lifecycle terminal nonce: %w", err)
	}
	cmd.LifecycleTerminal = &provider2.LifecycleTerminalRequest{
		ProtocolVersion: tunnel.LifecycleTerminalProtocolVersion,
		Nonce:           hex.EncodeToString(nonce),
		Context:         client.Context(),
		WorkspaceUID:    workspace.UID,
	}
	return nil
}

func (cmd *UpCmd) configureRun(workspaceID string) (bool, io.Writer, error) {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return false, nil, err
	}
	out := cmd.stdout()
	cmd.statusReporter, err = newStatusReporter(
		cmd.ResultFormat,
		out,
		log.InfoEnabled(),
		cmd.NoStatus && cmd.workerTask == nil,
	)
	if err == nil {
		cmd.statusReporter = withJournal(cmd.statusReporter, workspaceID)
	}
	return mode == output.ModeJSON, out, err
}

func (cmd *UpCmd) finishWithoutWorkspace(
	ctx context.Context,
	t *task.Task,
	emitJSON bool,
	out io.Writer,
) error {
	if err := status.Run(ctx, cmd.reporter(), status.Operation{
		Phase: status.PhaseReady,
	}, func(context.Context) error { return nil }); err != nil {
		return reportErr(err, emitJSON, out)
	}
	return succeedTask(t, nil)
}

// setUpTask tees the status reporter into the claimed task (if any),
// and records the workspace ID on it.
func (cmd *UpCmd) setUpTask(
	client client2.BaseWorkspaceClient,
	emitJSON bool,
	out io.Writer,
) (*task.Task, error) {
	t := cmd.workerTask
	if t != nil {
		cmd.statusReporter = status.Tee(cmd.statusReporter, t.Reporter())
		if err := t.SetWorkspaceID(client.Workspace()); err != nil {
			return nil, reportErr(err, emitJSON, out)
		}
	}
	return t, nil
}

// reporter falls back to a no-op when Run hasn't set one yet.
func (cmd *UpCmd) reporter() status.Reporter {
	if cmd.statusReporter == nil {
		return status.Nop()
	}
	return cmd.statusReporter
}

func (cmd *UpCmd) checkExtraDevContainerProvider(client client2.BaseWorkspaceClient) error {
	if cmd.ExtraDevContainerPath != "" && client.Provider() != "docker" {
		return fmt.Errorf("extra devcontainer file is only supported with local provider")
	}
	return nil
}

func (cmd *UpCmd) applyConfig(devsyConfig *config.Config) {
	if devsyConfig.ContextOptionBool(config.ContextOptionSSHStrictHostKeyChecking) {
		cmd.StrictHostKeyChecking = true
	}
	cmd.resolveDotfilesOptions(devsyConfig)
}

type finalizeUpArgs struct {
	devsyConfig *config.Config
	client      client2.BaseWorkspaceClient
	wctx        *workspaceContext
	emitJSON    bool
	out         io.Writer
}

// finalizeUp performs the post-up steps: workspace configuration, optional SSH
// tunnel, IDE launch, and terminal result emission. Split out to keep Run small.
func (cmd *UpCmd) finalizeUp(ctx context.Context, args *finalizeUpArgs) error {
	if err := cmd.configureWorkspacePhase(ctx, args); err != nil {
		return reportErr(err, args.emitJSON, args.out)
	}
	if cleanup := cmd.maybeStartTunnel(
		ctx,
		args.devsyConfig,
		args.client,
		args.wctx,
	); cleanup != nil {
		defer cleanup()
	}
	cmd.reconfigureSSHPhase(ctx, args)
	ideURL, err := cmd.launchIDEPhase(ctx, args)
	if err != nil {
		return reportErr(err, args.emitJSON, args.out)
	}
	cmd.publishAddress(ctx, args)
	if err := cmd.reportReady(ctx); err != nil {
		return reportErr(err, args.emitJSON, args.out)
	}
	if args.emitJSON {
		emitUpResult(args.wctx, ideURL, args.out)
	}
	if args.wctx.tunnelPort > 0 {
		log.Debugf(
			"ssh tunnel active on port %d, waiting for shutdown signal",
			args.wctx.tunnelPort,
		)
		<-ctx.Done()
	}
	return nil
}

func (cmd *UpCmd) configureWorkspacePhase(ctx context.Context, args *finalizeUpArgs) error {
	return status.Run(
		ctx,
		cmd.reporter(),
		status.Operation{Phase: status.PhaseConfiguringWorkspace},
		func(context.Context) error {
			return cmd.configureWorkspace(args.devsyConfig, args.client, args.wctx)
		},
	)
}

func (cmd *UpCmd) reconfigureSSHPhase(ctx context.Context, args *finalizeUpArgs) {
	if !cmd.ConfigureSSH || args.wctx.tunnelPort <= 0 {
		return
	}
	if err := status.Run(
		ctx,
		cmd.reporter(),
		status.Operation{Phase: status.PhaseConfiguringSSH},
		func(context.Context) error {
			return cmd.reconfigureSSHWithTunnel(args.devsyConfig, args.client, args.wctx)
		},
	); err != nil {
		log.Warnf("failed to reconfigure ssh with tunnel port: %v", err)
	}
}

func (cmd *UpCmd) launchIDEPhase(ctx context.Context, args *finalizeUpArgs) (string, error) {
	if cmd.IDELaunch == opener.LaunchSkip ||
		args.client.WorkspaceConfig().IDE.Name == string(config.IDENone) {
		return "", nil
	}
	var ideURL string
	err := status.Run(
		ctx,
		cmd.reporter(),
		status.Operation{Phase: status.PhaseLaunchingIDE},
		func(ctx context.Context) error {
			var err error
			ideURL, err = cmd.openIDE(ctx, args.devsyConfig, args.client, args.wctx)
			return err
		},
	)
	return ideURL, err
}

func (cmd *UpCmd) reportReady(ctx context.Context) error {
	return status.Run(
		ctx,
		cmd.reporter(),
		status.Operation{Phase: status.PhaseReady},
		func(context.Context) error { return nil },
	)
}

// maybeStartTunnel starts the SSH tunnel when enabled and returns its cleanup
// func, or nil if no tunnel is active. Failures are logged and demoted to a
// fallback ProxyCommand path.
func (cmd *UpCmd) maybeStartTunnel(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
	wctx *workspaceContext,
) func() {
	if !cmd.SSHTunnelMode &&
		devsyConfig.ContextOption(config.ContextOptionSSHTunnelMode) != config.BoolTrue {
		return nil
	}
	var tunnelPort int
	var tunnelCleanup func()
	err := status.Run(ctx, cmd.reporter(), status.Operation{
		Phase: status.PhaseStartingSSHTunnel,
	}, func(ctx context.Context) error {
		var err error
		tunnelPort, tunnelCleanup, err = cmd.startTunnel(ctx, devsyConfig, client, wctx)
		return err
	})
	if err != nil {
		log.Warnf("failed to start ssh tunnel, falling back to ProxyCommand: %v", err)
		return nil
	}
	wctx.tunnelPort = tunnelPort
	return tunnelCleanup
}

func (cmd *UpCmd) stdout() io.Writer {
	if cmd.Out != nil {
		return cmd.Out
	}
	return os.Stdout
}

// reportErr preserves the error for the command root, which owns final
// rendering. Status reporters already emitted the failed operation; writing a
// CLI error here would duplicate the root's final error envelope.
func reportErr(err error, _ bool, _ io.Writer) error {
	return err
}

// emitUpResult writes the JSON result envelope for a completed `up` invocation.
func emitUpResult(wctx *workspaceContext, ideURL string, out io.Writer) {
	containerID := config2.GetContainerID(wctx.result)
	workdir := wctx.workdir
	var warnings []string
	recovery := false
	if wctx.result != nil {
		warnings = wctx.result.HostWarnings
		recovery = wctx.result.RecoveryContainer
		if workdir == "" && wctx.result.SubstitutionContext != nil {
			workdir = wctx.result.SubstitutionContext.ContainerWorkspaceFolder
		}
	}
	_ = config2.WriteResultJSON(out, config2.ResultEnvelope{
		ContainerID:           containerID,
		RemoteUser:            wctx.user,
		RemoteWorkspaceFolder: workdir,
		URL:                   ideURL,
		Warnings:              warnings,
		Recovery:              recovery,
		RunID:                 wctx.runID,
	})
}

func (cmd *UpCmd) execute(cobraCmd *cobra.Command, args []string) (retErr error) {
	t, err := cmd.openTask()
	if err != nil {
		return err
	}
	cmd.workerTask = t
	defer func() {
		retErr = finalizeWorkerTask(t, retErr)
		cmd.workerTask = nil
	}()

	return cmd.executeUp(cobraCmd, args)
}

func (cmd *UpCmd) executeUp(cobraCmd *cobra.Command, args []string) error {
	if cmd.createOnly && (cmd.ID == "" || cmd.UID != "") {
		return fmt.Errorf("--create-only requires --id and cannot be combined with --uid")
	}
	if err := cmd.validate(); err != nil {
		return err
	}
	cmd.applyPullFromInsideContainerOverride(cobraCmd)
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return fmt.Errorf("load devsy config: %w", err)
	}
	if cmd.RestrictHostAccess {
		restricted.WithholdCredentials(devsyConfig)
	}
	cmd.applyConfig(devsyConfig)
	args, err = cmd.prepareBranch(cobraCmd.Context(), devsyConfig, args)
	if err != nil {
		return err
	}
	if cmd.Detach && cmd.taskID == "" {
		return cmd.runDetached(args, devsyConfig)
	}

	ctx, cancel := WithSignals(cobraCmd.Context())
	defer cancel()

	return cmd.resolveAndRun(ctx, devsyConfig, args)
}

// workspaceContext holds the result of workspace preparation.
type workspaceContext struct {
	result     *config2.Result
	user       string
	workdir    string
	tunnelPort int
	runID      string
}

func (cmd *UpCmd) applyPullFromInsideContainerOverride(cobraCmd *cobra.Command) {
	if !cobraCmd.Flags().Changed(names.PullFromInsideContainer) {
		return
	}
	value := cmd.pullFromInsideContainerFlag
	cmd.PullFromInsideContainerOverride = &value
}

// resolveDotfilesOptions populates DotfilesRepo and DotfilesScript
// from the CLI flags and config context options so they flow to the container.
func (cmd *UpCmd) resolveDotfilesOptions(devsyConfig *config.Config) {
	repo := devsyConfig.ContextOption(config.ContextOptionDotfilesURL)
	if cmd.DotfilesSource != "" {
		repo = cmd.DotfilesSource
	}
	cmd.DotfilesRepo = repo
	cmd.DotfilesSubmodules = devsyConfig.ContextOptionBool(config.ContextOptionDotfilesSubmodules)

	script := devsyConfig.ContextOption(config.ContextOptionDotfilesScript)
	if cmd.DotfilesScript != "" {
		script = cmd.DotfilesScript
	}
	cmd.CLIOptions.DotfilesScript = script

	if cmd.DotfilesTargetPath != "" {
		cmd.CLIOptions.DotfilesTargetPath = cmd.DotfilesTargetPath
	}
}

// prepareWorkspace handles initial setup and validation.
func (cmd *UpCmd) prepareWorkspace(client client2.BaseWorkspaceClient) {
	if cmd.Reset {
		cmd.Recreate = true
	}

	targetIDE := client.WorkspaceConfig().IDE.Name
	if cmd.IDE != "" {
		targetIDE = cmd.IDE
	}

	if ide.ReusesAuthSock(targetIDE) {
		cmd.SSHAuthSockID = randStringBytes(10)
		log.Debug("reusing SSH_AUTH_SOCK", cmd.SSHAuthSockID)
	}
}

// executeDevsyUp runs the agent and returns workspace context. The run that
// retains its build and lifecycle output starts here so the foreground command,
// the detached worker and the headless path all record the same way.
func (cmd *UpCmd) executeDevsyUp(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) (*workspaceContext, error) {
	run := cmd.startSetupRun(client)
	cmd.setupHop = tunnelserver.NewSetupLogHop(ctx, tunnelserver.HopOptions{
		Session: run, Receive: true,
	})
	defer cmd.setupHop.Close()
	wctx, err := cmd.runDevsyUp(run.Context(ctx), devsyConfig, client)
	run.Finish(err, true)
	cmd.recordActivity(client.WorkspaceConfig(), err)
	if err != nil {
		return nil, clierr.WithContext(err, run.FailureContext())
	}
	if wctx != nil && run != nil {
		wctx.runID = run.RunID
	}

	return wctx, nil
}

func (cmd *UpCmd) recordActivity(ws *provider2.Workspace, err error) {
	if cmd.createdWorkspace {
		activity.Record(activity.WorkspaceCreate, ws, err, activity.Detail{})
	}
	activity.Record(activity.WorkspaceStart, ws, err, activity.Detail{})
}

func (cmd *UpCmd) runDevsyUp(
	ctx context.Context,
	devsyConfig *config.Config,
	client client2.BaseWorkspaceClient,
) (*workspaceContext, error) {
	result, err := cmd.devsyUp(ctx, devsyConfig, client)
	if err := validateUpResult(result, err); err != nil {
		return nil, err
	}
	// Guard against a result that lacks the substitution context - that
	// indicates the agent returned a half-populated result (e.g. an inner
	// container-setup failure that didn't carry through as result.Error).
	// Without this, downstream openIDE would nil-deref on
	// SubstitutionContext.ContainerWorkspaceFolder.
	if result.SubstitutionContext == nil {
		return nil, fmt.Errorf(
			"agent returned an incomplete result (missing substitution context); " +
				"check earlier logs for the underlying setup failure",
		)
	}

	user := config2.GetRemoteUser(result)
	workdir := cmd.resolveWorkdir(result, client)
	return &workspaceContext{result: result, user: user, workdir: workdir}, nil
}

// validateUpResult turns the (result, err) pair from devsyUp into a single
// error. It prefers the structured message the agent forwarded in the result
// over the generic transport error so callers see the actual cause; when both
// are present the transport error is wrapped for the full chain.
func validateUpResult(result *config2.Result, err error) error {
	if resultErr := result.Err(); resultErr != nil {
		if err != nil {
			return fmt.Errorf("start workspace: %w: %w", resultErr, err)
		}
		return fmt.Errorf("start workspace: %w", resultErr)
	}
	if err != nil {
		return fmt.Errorf("start workspace: %w", err)
	}
	if result == nil {
		return config2.ErrNoAgentResult
	}
	return nil
}

// resolveWorkdir determines the container workspace folder, honoring a git
// subpath and an explicit --workspace-folder override.
func (cmd *UpCmd) resolveWorkdir(
	result *config2.Result,
	client client2.BaseWorkspaceClient,
) string {
	workdir := ""
	if result.MergedConfig != nil && result.MergedConfig.WorkspaceFolder != "" {
		workdir = result.MergedConfig.WorkspaceFolder
	}
	if client.WorkspaceConfig().Source.GitSubPath != "" {
		result.SubstitutionContext.ContainerWorkspaceFolder = filepath.Join(
			result.SubstitutionContext.ContainerWorkspaceFolder,
			client.WorkspaceConfig().Source.GitSubPath,
		)
		workdir = result.SubstitutionContext.ContainerWorkspaceFolder
	}
	if cmd.WorkspaceFolder != "" {
		result.SubstitutionContext.ContainerWorkspaceFolder = cmd.WorkspaceFolder
		workdir = cmd.WorkspaceFolder
	}
	return workdir
}

var shutdownSignals = []os.Signal{
	os.Interrupt, syscall.SIGHUP, syscall.SIGTERM, syscall.SIGQUIT,
}

// WithSignals returns a context cancelled on the first shutdown signal so
// deferred cleanup can run, and forces exit on a second signal. The returned
// func must be called to release the signal handler.
func WithSignals(ctx context.Context) (context.Context, func()) {
	ctx, stop := signal.NotifyContext(ctx, shutdownSignals...)

	// done lets the force-shutdown watcher exit once cleanup runs; stop()
	// alone wouldn't wake it.
	done := make(chan struct{})
	go watchForForceShutdown(ctx, done)

	return ctx, func() {
		stop()
		close(done)
	}
}

// watchForForceShutdown waits for the first-signal cancellation, then forces
// exit if a second signal arrives before cleanup closes done.
func watchForForceShutdown(ctx context.Context, done <-chan struct{}) {
	select {
	case <-ctx.Done():
	case <-done:
		return
	}
	// Skip the second-signal wait if cleanup already closed done.
	select {
	case <-done:
		return
	default:
	}

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, shutdownSignals...)
	select {
	case <-signals:
		terminal.RestoreAll()
		os.Exit(1) // second signal - force shutdown
	case <-done:
		signal.Stop(signals)
	}
}

func finalizeWorkerTask(t *task.Task, err error) error {
	if t == nil {
		return err
	}
	if err != nil {
		if failErr := t.Fail(err); failErr != nil {
			err = errors.Join(err, fmt.Errorf("record detached task failure: %w", failErr))
		}
	}
	if releaseErr := t.ReleaseWorkerLock(); releaseErr != nil {
		err = errors.Join(err, fmt.Errorf("release detached worker lock: %w", releaseErr))
	}
	return err
}
