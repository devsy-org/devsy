package cmdinternal

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/workspace"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/docker"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

// RunUserCommandsCmd holds the run-user-commands command flags.
type RunUserCommandsCmd struct {
	*flags.GlobalFlags

	WorkspaceFolder         string
	ContainerID             string
	DockerPath              string
	Config                  string
	OverrideConfig          string
	RemoteEnv               []string
	IDLabels                []string
	Prebuild                bool
	SkipNonBlockingCommands bool
	SkipPostCreate          bool
	SkipPostStart           bool
	SkipPostAttach          bool
	SkipOnCreate            bool
	SkipUpdateContent       bool
	statusReporter          status.Reporter
	// identity is the resolved Devsy workspace, set only on the
	// workspace-resolved path.
	identity *workspaceIdentity
}

type workspaceIdentity struct {
	context, uid, id string
}

// NewRunUserCommandsCmd creates a new run-user-commands command.
func NewRunUserCommandsCmd(f *flags.GlobalFlags) *cobra.Command {
	cmd := &RunUserCommandsCmd{GlobalFlags: f}
	runE := func(cobraCmd *cobra.Command, _ []string) error {
		return cmd.Run(cobraCmd.Context())
	}

	runCmd := &cobra.Command{
		Use:   "run-user-commands",
		Short: "Executes lifecycle commands in a running workspace container",
		RunE:  runE,
	}

	cmd.registerFlags(runCmd)

	runCmd.MarkFlagsOneRequired(names.WorkspaceFolder, names.ContainerID)

	return runCmd
}

// NewRunUserCommandsCmdAlias creates the hidden camelCase alias for devcontainer CLI compat.
func NewRunUserCommandsCmdAlias(f *flags.GlobalFlags) *cobra.Command {
	primary := NewRunUserCommandsCmd(f)
	primary.Use = "runUserCommands"
	primary.Hidden = true
	return primary
}

const updateContentCommand = "updateContentCommand"

func newLifecycleStatusReporter(
	resultFormat string,
	out *os.File,
	verbose bool,
	noStatus bool,
) (status.Reporter, error) {
	return status.NewCLIReporter(status.CLIOptions{
		Format:   resultFormat,
		Out:      out,
		Prefix:   "lifecycle",
		Verbose:  verbose,
		NoStatus: noStatus,
		Pipeline: status.PipelineWorkspaceUp,
		Labels: map[status.Phase]string{
			status.PhaseRunningLifecycleHook: "running lifecycle hooks",
			status.PhaseReady:                "ready",
		},
		Envelope: func(e status.Event) error {
			return devcconfig.WriteStatusJSON(out, e)
		},
	})
}

// Run executes the run-user-commands logic.
func (cmd *RunUserCommandsCmd) Run(ctx context.Context) error {
	if err := cmd.validate(); err != nil {
		return err
	}
	reporter, err := newLifecycleStatusReporter(
		cmd.ResultFormat,
		os.Stderr,
		log.InfoEnabled(),
		cmd.NoStatus,
	)
	if err != nil {
		return err
	}
	cmd.statusReporter = reporter

	if cmd.ContainerID != "" {
		return cmd.runWithContainerID(ctx)
	}

	params, result, err := cmd.resolveContainer(ctx)
	if err != nil {
		return err
	}

	recording := cmd.beginRunRecording(params)
	err = cmd.runLifecycleHooks(params, result)
	recording.end(ctx, err)
	if err != nil {
		return err
	}

	user := devcconfig.GetRemoteUser(result)
	log.Debugf("lifecycle commands completed for container %s", params.ContainerID)
	_ = devcconfig.WriteResultJSON(os.Stderr, devcconfig.ResultEnvelope{
		ContainerID:           params.ContainerID,
		RemoteUser:            user,
		RemoteWorkspaceFolder: params.Workdir,
	})
	return nil
}

func (cmd *RunUserCommandsCmd) registerFlags(runCmd *cobra.Command) {
	cmd.registerTargetFlags(runCmd)
	cmd.registerConfigFlags(runCmd)
	cmd.registerEnvFlags(runCmd)
	cmd.registerLifecycleFlags(runCmd)
}

func (cmd *RunUserCommandsCmd) registerTargetFlags(runCmd *cobra.Command) {
	cliflags.Add(
		runCmd,
		cliflags.String(
			&cmd.WorkspaceFolder,
			names.WorkspaceFolder,
			"",
			"Path to the workspace folder",
		),
		cliflags.String(
			&cmd.ContainerID,
			names.ContainerID,
			"",
			"Target a specific container by ID",
		),
		cliflags.String(
			&cmd.DockerPath,
			names.DockerPath,
			"",
			"Path to the docker/podman executable (defaults to 'docker')",
		),
	)
}

func (cmd *RunUserCommandsCmd) registerConfigFlags(runCmd *cobra.Command) {
	cliflags.Add(
		runCmd,
		cliflags.String(
			&cmd.Config,
			names.Config,
			"",
			"Path to the devcontainer.json configuration file",
		),
		cliflags.String(
			&cmd.OverrideConfig,
			names.OverrideConfig,
			"",
			"Path to an additional devcontainer.json file to override the primary configuration",
		),
	)
}

func (cmd *RunUserCommandsCmd) registerEnvFlags(runCmd *cobra.Command) {
	cliflags.Add(
		runCmd,
		cliflags.StringArray(
			&cmd.RemoteEnv,
			names.RemoteEnv,
			[]string{},
			"Environment variables to set in the container (KEY=VALUE format, can be specified multiple times)",
		),
		cliflags.StringArray(
			&cmd.IDLabels,
			names.IDLabel,
			[]string{},
			"Override the default container identification labels (format: key=value, can be specified multiple times)",
		),
	)
}

func (cmd *RunUserCommandsCmd) registerLifecycleFlags(runCmd *cobra.Command) {
	cliflags.Add(
		runCmd,
		cliflags.Bool(
			&cmd.Prebuild,
			names.Prebuild,
			false,
			"Stop lifecycle execution after onCreateCommand and updateContentCommand",
		),
		cliflags.Bool(
			&cmd.SkipNonBlockingCommands,
			names.SkipNonBlockingCommands,
			false,
			"Skip non-blocking lifecycle commands (stop after the waitFor-configured command)",
		),
		cliflags.Bool(
			&cmd.SkipPostCreate,
			names.SkipPostCreate,
			false,
			"Skip running postCreateCommand",
		),
		cliflags.Bool(
			&cmd.SkipPostStart,
			names.SkipPostStart,
			false,
			"Skip running postStartCommand",
		),
		cliflags.Bool(
			&cmd.SkipPostAttach,
			names.SkipPostAttach,
			false,
			"Skip running postAttachCommand",
		),
		cliflags.Bool(&cmd.SkipOnCreate, names.SkipOnCreate, false, "Skip running onCreateCommand"),
		cliflags.Bool(
			&cmd.SkipUpdateContent,
			names.SkipUpdateContent,
			false,
			"Skip running updateContentCommand",
		),
	)
}

func (cmd *RunUserCommandsCmd) validate() error {
	if cmd.ContainerID != "" && cmd.WorkspaceFolder == "" && cmd.Config == "" {
		return fmt.Errorf(
			"--config is required when --container-id is used without --workspace-folder",
		)
	}
	if err := cmd.validateRemoteEnv(); err != nil {
		return err
	}
	return devcconfig.ValidateIDLabels(cmd.IDLabels)
}

func (cmd *RunUserCommandsCmd) validateRemoteEnv() error {
	for _, env := range cmd.RemoteEnv {
		parts := strings.SplitN(env, "=", 2)
		if len(parts) != 2 || parts[0] == "" {
			return fmt.Errorf("invalid remote-env value %q: must be KEY=VALUE format", env)
		}
	}
	return nil
}

func (cmd *RunUserCommandsCmd) runWithContainerID(ctx context.Context) error {
	helper := &docker.DockerHelper{DockerCommand: cmd.resolveDockerPath()}

	containerDetails, err := cmd.inspectRunningContainer(ctx, helper)
	if err != nil {
		return err
	}

	result, err := cmd.loadContainerIDConfig(ctx, containerDetails)
	if err != nil {
		return err
	}

	workdir := containerDetails.Config.WorkingDir
	if result.MergedConfig.WorkspaceFolder != "" {
		workdir = result.MergedConfig.WorkspaceFolder
	}

	envArgs := workspace.BuildLifecycleEnvArgs(result)
	envArgs = append(envArgs, cmd.buildCLIRemoteEnvArgs()...)

	params := &workspace.LifecycleExecParams{
		Ctx:         ctx,
		Helper:      helper,
		ContainerID: containerDetails.ID,
		EnvArgs:     envArgs,
		Workdir:     workdir,
		User:        devcconfig.GetRemoteUser(result),
		Recorder:    workspacelogs.RecorderFrom(ctx),
	}

	if err := cmd.runLifecycleHooks(params, result); err != nil {
		return err
	}

	user := devcconfig.GetRemoteUser(result)
	log.Debugf("lifecycle commands completed for container %s", params.ContainerID)
	_ = devcconfig.WriteResultJSON(os.Stderr, devcconfig.ResultEnvelope{
		ContainerID:           params.ContainerID,
		RemoteUser:            user,
		RemoteWorkspaceFolder: params.Workdir,
	})
	return nil
}

func (cmd *RunUserCommandsCmd) parseReplayConfig(
	ctx context.Context,
) (*devcconfig.DevContainerConfig, error) {
	if filepath.IsAbs(cmd.Config) {
		return devcconfig.ParseDevContainerJSONFile(ctx, cmd.Config)
	}
	folder := cmd.WorkspaceFolder
	if folder == "" {
		folder = "."
	}
	return devcconfig.ParseDevContainerJSON(ctx, folder, cmd.Config)
}

func (cmd *RunUserCommandsCmd) resolveDockerPath() string {
	if cmd.DockerPath != "" {
		return cmd.DockerPath
	}
	return workspace2.DefaultDockerCommand
}

func (cmd *RunUserCommandsCmd) inspectRunningContainer(
	ctx context.Context,
	helper *docker.DockerHelper,
) (*devcconfig.ContainerDetails, error) {
	details, err := helper.InspectContainers(ctx, []string{cmd.ContainerID})
	if err != nil {
		return nil, fmt.Errorf("inspect container %s: %w", cmd.ContainerID, err)
	}
	if len(details) == 0 {
		errMsg := fmt.Sprintf("container %s not found", cmd.ContainerID)
		return nil, errors.New(errMsg)
	}

	containerDetails := &details[0]
	if containerDetails.State.Status != devcconfig.ContainerStatusRunning {
		errMsg := fmt.Sprintf(
			"container %s is not running (status: %s)",
			cmd.ContainerID,
			containerDetails.State.Status,
		)
		return nil, errors.New(errMsg)
	}
	return containerDetails, nil
}

func (cmd *RunUserCommandsCmd) loadContainerIDConfig(
	ctx context.Context,
	containerDetails *devcconfig.ContainerDetails,
) (*devcconfig.Result, error) {
	devContainerConfig, err := cmd.parseReplayConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("parse devcontainer config: %w", err)
	}
	if devContainerConfig == nil {
		errMsg := "no devcontainer configuration found"
		return nil, errors.New(errMsg)
	}

	mergedConfig, err := devcconfig.MergeConfiguration(devContainerConfig, nil)
	if err != nil {
		return nil, fmt.Errorf("merge configuration: %w", err)
	}

	if err := cmd.applyOverrideConfig(ctx, mergedConfig); err != nil {
		return nil, err
	}

	return &devcconfig.Result{
		MergedConfig:     mergedConfig,
		ContainerDetails: containerDetails,
	}, nil
}

func (cmd *RunUserCommandsCmd) applyOverrideConfig(
	ctx context.Context,
	mergedConfig *devcconfig.MergedDevContainerConfig,
) error {
	if cmd.OverrideConfig == "" {
		return nil
	}
	if err := devcconfig.MergeExtraRemoteEnv(ctx, mergedConfig, cmd.OverrideConfig); err != nil {
		return fmt.Errorf("apply override config: %w", err)
	}
	return nil
}

func (cmd *RunUserCommandsCmd) buildCLIRemoteEnvArgs() []string {
	if len(cmd.RemoteEnv) == 0 {
		return nil
	}
	args := make([]string, 0, len(cmd.RemoteEnv)*2)
	for _, env := range cmd.RemoteEnv {
		args = append(args, "-e", env)
	}
	return args
}

func (cmd *RunUserCommandsCmd) resolveContainer(
	ctx context.Context,
) (*workspace.LifecycleExecParams, *devcconfig.Result, error) {
	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return nil, nil, err
	}

	client, err := workspace2.Get(ctx, workspace2.GetOptions{
		DevsyConfig: devsyConfig,
		Args:        []string{cmd.WorkspaceFolder},
		Owner:       cmd.Owner,
	})
	if err != nil {
		return nil, nil, fmt.Errorf("resolve workspace: %w", err)
	}

	workspaceConfig := client.WorkspaceConfig()
	cmd.identity = &workspaceIdentity{
		context: workspaceConfig.Context, uid: workspaceConfig.UID, id: workspaceConfig.ID,
	}
	runtime, err := workspace2.NewContainerRuntime(workspaceConfig, cmd.DockerPath)
	if err != nil {
		return nil, nil, err
	}

	containerDetails, err := runtime.FindRunning(
		ctx, devcontainer.GetRunnerIDFromWorkspace(workspaceConfig), cmd.IDLabels,
	)
	if err != nil {
		return nil, nil, err
	}

	result := workspace2.LoadExecResult(workspaceConfig, containerDetails)
	if result == nil || result.MergedConfig == nil {
		return nil, nil, fmt.Errorf("no workspace result found; lifecycle commands unavailable")
	}

	if err := cmd.applyOverrideConfig(ctx, result.MergedConfig); err != nil {
		return nil, nil, err
	}

	envArgs := workspace.BuildLifecycleEnvArgs(result)
	envArgs = append(envArgs, cmd.buildCLIRemoteEnvArgs()...)

	params := &workspace.LifecycleExecParams{
		Ctx: ctx,
		Helper: &docker.DockerHelper{
			DockerCommand: runtime.Command(),
			Environment:   runtime.Environment(),
		},
		ContainerID: containerDetails.ID,
		EnvArgs:     envArgs,
		Workdir:     workspace2.ResolveExecWorkdir(result, client.Workspace()),
		User:        devcconfig.GetRemoteUser(result),
	}
	return params, result, nil
}

func (cmd *RunUserCommandsCmd) runLifecycleHooks(
	params *workspace.LifecycleExecParams,
	result *devcconfig.Result,
) error {
	return status.Run(params.Ctx, cmd.statusReporter, status.Operation{
		Phase: status.PhaseRunningLifecycleHook,
	}, func(ctx context.Context) error {
		params.Ctx = ctx
		return cmd.runLifecycleHooksUnscoped(params, result)
	})
}

type lifecycleHook struct {
	name string
	cmds []types.LifecycleHook
	skip bool
}

func (cmd *RunUserCommandsCmd) runLifecycleHooksUnscoped(
	params *workspace.LifecycleExecParams,
	result *devcconfig.Result,
) error {
	hooks := []lifecycleHook{
		{"onCreateCommand", result.MergedConfig.OnCreateCommands, cmd.SkipOnCreate},
		{updateContentCommand, result.MergedConfig.UpdateContentCommands, cmd.SkipUpdateContent},
		{"postCreateCommand", result.MergedConfig.PostCreateCommands, cmd.SkipPostCreate},
		{"postStartCommand", result.MergedConfig.PostStartCommands, cmd.SkipPostStart},
		{"postAttachCommand", result.MergedConfig.PostAttachCommands, cmd.SkipPostAttach},
	}

	waitForBoundary := resolveWaitForBoundary(hooks, result)
	prebuildBoundary := 0
	if cmd.Prebuild {
		prebuildBoundary = resolveWaitForBoundary(hooks, nil)
	}
	boundaryName := "initializeCommand"
	if waitForBoundary >= 0 {
		boundaryName = hooks[waitForBoundary].name
	}

	for i, hook := range hooks {
		if cmd.shouldStopLifecycle(i, prebuildBoundary, waitForBoundary, boundaryName) {
			return nil
		}
		if hook.skip {
			log.Debugf("skipping %s (--skip flag set)", hook.name)
			continue
		}
		if err := execLifecycleHooks(params, hook.name, hook.cmds); err != nil {
			return err
		}
	}
	return nil
}

func (cmd *RunUserCommandsCmd) shouldStopLifecycle(
	i, prebuildBoundary, waitForBoundary int,
	boundaryName string,
) bool {
	if cmd.Prebuild && i > prebuildBoundary {
		log.Debugf(
			"stopping lifecycle execution (%s: after %s)",
			names.Flag(names.Prebuild),
			updateContentCommand,
		)
		return true
	}
	if cmd.SkipNonBlockingCommands && i > waitForBoundary {
		log.Debugf(
			"stopping lifecycle execution (--skip-non-blocking-commands: after %s)",
			boundaryName,
		)
		return true
	}
	return false
}

func execLifecycleHooks(
	params *workspace.LifecycleExecParams,
	name string,
	cmds []types.LifecycleHook,
) error {
	for i, h := range cmds {
		indexed := *params
		indexed.HookIndex = i
		if err := workspace.ExecLifecycleHook(&indexed, name, h); err != nil {
			return fmt.Errorf("lifecycle hooks: %s: %w", name, err)
		}
	}
	return nil
}

func resolveWaitForBoundary(hooks []lifecycleHook, result *devcconfig.Result) int {
	waitFor := updateContentCommand
	if result != nil && result.MergedConfig != nil && result.MergedConfig.WaitFor != "" {
		waitFor = result.MergedConfig.WaitFor
	}
	if waitFor == "initializeCommand" {
		return -1
	}
	fallback := 0
	for i, hook := range hooks {
		if hook.name == updateContentCommand {
			fallback = i
		}
		if hook.name == waitFor {
			return i
		}
	}
	return fallback
}

// runRecording is the fresh run opened for one run-user-commands invocation.
// A nil value records nothing.
type runRecording struct {
	store *workspacelogs.Store
	rec   *workspacelogs.Recorder
	runID string
}

// beginRunRecording opens a new run for the resolved workspace and installs a
// recorder on params. It never fails the command: any store error is logged
// at debug level and recording is skipped. A container without a Devsy
// workspace identity is not recorded.
func (cmd *RunUserCommandsCmd) beginRunRecording(
	params *workspace.LifecycleExecParams,
) *runRecording {
	id := cmd.identity
	if id == nil || id.uid == "" {
		return nil
	}
	store, err := workspacelogs.OpenDefault()
	if err != nil {
		log.Debugf("workspace history unavailable: %v", err)
		return nil
	}
	m, err := store.CreateRun(workspacelogs.RunSpec{
		Context: id.context, WorkspaceIDAtStart: id.id, Command: "run-user-commands",
	})
	if err == nil {
		err = store.BindWorkspace(m.RunID, id.uid, id.id)
	}
	if err != nil {
		log.Debugf("workspace history unavailable: %v", err)
		return nil
	}
	rec, err := workspacelogs.NewRecorder(workspacelogs.RecorderOptions{
		Backend:  store,
		RunID:    m.RunID,
		Location: workspacelogs.LocationContainer,
		Redactor: workspace.EnvArgsRedactor(params.EnvArgs),
	})
	if err != nil {
		log.Debugf("workspace history recorder unavailable: %v", err)
	}
	_ = store.SetCommandState(m.RunID, workspacelogs.CommandRunning)
	params.Recorder = rec
	params.Ctx = workspacelogs.WithRecorder(params.Ctx, rec)

	return &runRecording{store: store, rec: rec, runID: m.RunID}
}

// end closes the recorder and records the command outcome.
func (r *runRecording) end(ctx context.Context, runErr error) {
	if r == nil {
		return
	}
	r.rec.Close(workspacelogs.ProducerTerminal, true)
	state := workspacelogs.CommandSucceeded
	switch {
	case runErr == nil:
	case ctx.Err() != nil:
		state = workspacelogs.CommandCanceled
	default:
		state = workspacelogs.CommandFailed
	}
	if err := r.store.SetCommandState(r.runID, state); err != nil {
		log.Debugf("record run command state: %v", err)
	}
}
