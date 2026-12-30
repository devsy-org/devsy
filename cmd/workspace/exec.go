package workspace

import (
	"cmp"
	"context"
	"fmt"
	"math"
	"os"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/cmd/completion"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/docker"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/output"
	"github.com/devsy-org/devsy/internal/status"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
	"golang.org/x/term"
)

type ExecCmd struct {
	*flags.GlobalFlags

	WorkspaceName       string
	WorkspaceFolder     string
	ContainerID         string
	DockerPath          string
	User                string
	RemoteEnv           []string
	DefaultUserEnvProbe string
	IDLabels            []string
	ContainerDataFolder string
	SkipPostCreate      bool
	statusReporter      status.Reporter
	setup               cliflags.SetupGate
}

func NewExecCmd(f *flags.GlobalFlags) *cobra.Command {
	cmd := &ExecCmd{GlobalFlags: f}
	execCmd := &cobra.Command{
		Use:   "exec [workspace-name] [flags] -- <cmd> [args...]",
		Short: "Run a command in a workspace",
		Args:  cobra.MinimumNArgs(1),
		ValidArgsFunction: func(
			cobraCmd *cobra.Command, args []string, toComplete string,
		) ([]string, cobra.ShellCompDirective) {
			return completion.GetWorkspaceSuggestions(
				cobraCmd.Root(),
				completion.SuggestionRequest{
					Context:    cmd.Context,
					Provider:   cmd.Provider,
					Args:       args,
					ToComplete: toComplete,
					Owner:      cmd.Owner,
				},
			)
		},
		RunE: func(cobraCmd *cobra.Command, args []string) error {
			ctx := cobraCmd.Context()

			dash := cobraCmd.ArgsLenAtDash()
			var nameArgs, cmdArgs []string
			if dash >= 0 {
				nameArgs = args[:dash]
				cmdArgs = args[dash:]
			} else {
				cmdArgs = args
			}

			if len(nameArgs) > 1 {
				return fmt.Errorf("expected at most one workspace name, got %d", len(nameArgs))
			}
			if len(nameArgs) == 1 {
				cmd.WorkspaceName = nameArgs[0]
			}
			if len(cmdArgs) == 0 {
				return fmt.Errorf("a command to execute is required after --")
			}

			return cmd.Run(ctx, cmdArgs)
		},
	}

	addExecFlags(execCmd, cmd)
	cmd.setup.Register(execCmd)
	execCmd.PreRunE = cmd.setup.Validate

	return execCmd
}

func addExecFlags(execCmd *cobra.Command, cmd *ExecCmd) {
	cliflags.Add(
		execCmd,
		cliflags.String(&cmd.WorkspaceFolder, names.WorkspaceFolder, "",
			"Path to the workspace folder"),
		cliflags.String(&cmd.ContainerID, names.ContainerID, "",
			"Target a specific container by ID"),
		cliflags.String(&cmd.DockerPath, names.DockerPath, "",
			"Path to the docker/podman executable (defaults to 'docker')"),
		cliflags.String(
			&cmd.User,
			names.User,
			"",
			"Run as this user instead of the workspace remote user",
		),
		cliflags.StringSlice(&cmd.RemoteEnv, names.RemoteEnv, nil,
			"Environment variables to set in the container (KEY=VALUE format)"),
		cliflags.Bool(&cmd.SkipPostCreate, names.SkipPostCreate, false,
			"Skip running postCreateCommand"),
	)
	cliflags.RegisterDevContainerModifierFlags(execCmd.Flags(), cliflags.DevContainerModifierFlags{
		UserEnvProbe:        &cmd.DefaultUserEnvProbe,
		IDLabels:            &cmd.IDLabels,
		ContainerDataFolder: &cmd.ContainerDataFolder,
	})
}

func (cmd *ExecCmd) Run(ctx context.Context, args []string) error {
	cmd.warnUnsupportedFlags()

	if err := cmd.validateExecFlags(); err != nil {
		return err
	}
	reporter, err := newWorkspaceStatusReporter(
		cmd.ResultFormat,
		os.Stderr,
		log.InfoEnabled(),
		cmd.NoStatus,
	)
	if err != nil {
		return err
	}
	cmd.statusReporter = reporter

	// Must run before the container-id branch below, else name+container-id would
	// silently take the container path instead of erroring.
	if cmd.WorkspaceName != "" && (cmd.WorkspaceFolder != "" || cmd.ContainerID != "") {
		return errFolderNameConflict
	}

	if cmd.ContainerID != "" {
		return cmd.runWithContainerID(ctx, args)
	}

	return cmd.runWithWorkspace(ctx, args)
}

func (cmd *ExecCmd) warnUnsupportedFlags() {
	if cmd.ContainerDataFolder != "" {
		log.Warnf("--container-data-folder is accepted but not yet implemented for exec")
	}
	if cmd.SkipPostCreate {
		log.Warnf("--skip-post-create is accepted but not yet implemented for exec")
	}
}

func (cmd *ExecCmd) validateExecFlags() error {
	if cmd.setup.Run != "" && cmd.WorkspaceName == "" {
		return fmt.Errorf("%s requires a named workspace", names.Flag(names.RequireSetup))
	}
	if err := cmd.validateRemoteEnv(); err != nil {
		return err
	}
	if err := devcconfig.ValidateIDLabels(cmd.IDLabels); err != nil {
		return err
	}
	if _, err := output.ResolveMode(cmd.ResultFormat); err != nil {
		return err
	}
	return nil
}

func (cmd *ExecCmd) resolveExecArgs() ([]string, error) {
	cwd := ""
	if cmd.WorkspaceName == "" && cmd.WorkspaceFolder == "" {
		var err error
		cwd, err = os.Getwd()
		if err != nil {
			return nil, fmt.Errorf("determine current directory: %w", err)
		}
	}
	return resolveExecTarget(cmd, cwd)
}

func (cmd *ExecCmd) runWithWorkspace(ctx context.Context, args []string) error {
	getArgs, err := cmd.resolveExecArgs()
	if err != nil {
		return err
	}

	devsyConfig, err := config.LoadConfig(cmd.Context, cmd.Provider)
	if err != nil {
		return err
	}

	client, err := workspace2.Get(ctx, workspace2.GetOptions{
		DevsyConfig: devsyConfig,
		Args:        getArgs,
		Owner:       cmd.Owner,
	})
	if err != nil {
		return fmt.Errorf("resolve workspace: %w", err)
	}

	if err := cmd.checkSetup(ctx, devsyConfig, client); err != nil {
		return err
	}
	workspaceConfig := client.WorkspaceConfig()
	runtime, err := workspace2.NewWorkspaceRuntime(devsyConfig, client, cmd.DockerPath)
	if err != nil {
		return err
	}

	containerDetails, err := runtime.FindRunning(
		ctx, devcontainer.GetRunnerIDFromWorkspace(workspaceConfig), cmd.IDLabels,
	)
	if err != nil {
		return err
	}

	result := workspace2.LoadExecResult(workspaceConfig, containerDetails)
	workdir := workspace2.ResolveExecWorkdir(result, client.Workspace())
	user := cmp.Or(cmd.User, devcconfig.GetRemoteUser(result))
	userEnvProbe := resolveUserEnvProbe(result, cmd.DefaultUserEnvProbe)

	target := workspace2.ContainerTarget{
		ContainerID: containerDetails.ID,
		User:        user,
	}
	probedEnv := runtime.ProbeEnv(ctx, target, userEnvProbe)
	envMap := workspace2.BuildExecEnv(result, cmd.RemoteEnv, probedEnv)
	if err := addLimitEnv(client, envMap, cmd.RemoteEnv); err != nil {
		return err
	}

	return cmd.execAndReport(ctx, execOpts{
		runtime: runtime,
		target:  target,
		workdir: workdir,
		envMap:  envMap,
	}, args, devcconfig.ResultEnvelope{
		ContainerID:           containerDetails.ID,
		RemoteUser:            user,
		RemoteWorkspaceFolder: workdir,
	})
}

func addLimitEnv(
	client client2.BaseWorkspaceClient,
	env map[string]string,
	given []string,
) error {
	state, err := netlimit.Load(client.Context(), client.Workspace())
	if err != nil || state == nil {
		return err
	}
	for name, value := range state.Environment() {
		if !slices.ContainsFunc(given, func(a string) bool {
			return strings.HasPrefix(a, name+"=")
		}) {
			env[name] = value
		}
	}
	return nil
}

func (cmd *ExecCmd) execAndReport(
	ctx context.Context,
	opts execOpts,
	args []string,
	envelope devcconfig.ResultEnvelope,
) error {
	mode, err := output.ResolveMode(cmd.ResultFormat)
	if err != nil {
		return err
	}
	emitJSON := mode == output.ModeJSON

	if err := status.Run(ctx, cmd.statusReporter, status.Operation{
		Phase: status.PhaseRunningCommand,
		Step:  "container command",
	}, func(ctx context.Context) error {
		return cmd.execInContainer(ctx, opts, args)
	}); err != nil {
		return err
	}

	if emitJSON {
		_ = devcconfig.WriteResultJSON(os.Stderr, envelope)
	}
	return nil
}

func (cmd *ExecCmd) runWithContainerID(ctx context.Context, args []string) error {
	runtime := workspace2.NewDockerRuntime(nil, cmd.DockerPath)
	helper := &docker.DockerHelper{DockerCommand: runtime.DockerCommand()}

	details, err := helper.InspectContainers(ctx, []string{cmd.ContainerID})
	if err != nil {
		return fmt.Errorf("inspect container %s: %w", cmd.ContainerID, err)
	}
	if len(details) == 0 {
		return fmt.Errorf("container %s not found", cmd.ContainerID)
	}

	containerDetails := &details[0]
	if containerDetails.State.Status != devcconfig.ContainerStatusRunning {
		return fmt.Errorf(
			"container %s is not running (status: %s)",
			cmd.ContainerID,
			containerDetails.State.Status,
		)
	}

	userEnvProbe := cmd.DefaultUserEnvProbe
	target := workspace2.ContainerTarget{
		ContainerID: containerDetails.ID,
		User:        cmd.User,
	}
	probedEnv := runtime.ProbeEnv(ctx, target, userEnvProbe)
	envMap := workspace2.BuildExecEnv(nil, cmd.RemoteEnv, probedEnv)

	workdir := containerDetails.Config.WorkingDir

	return cmd.execAndReport(ctx, execOpts{
		runtime: runtime,
		target:  target,
		workdir: workdir,
		envMap:  envMap,
	}, args, devcconfig.ResultEnvelope{
		ContainerID:           containerDetails.ID,
		RemoteUser:            cmd.User,
		RemoteWorkspaceFolder: workdir,
	})
}

var errFolderNameConflict = fmt.Errorf(
	"specify either a workspace name or %s/%s, not both",
	names.Flag(names.WorkspaceFolder), names.Flag(names.ContainerID),
)

// resolveExecTarget decides what string is handed to workspace.Get.
// Precedence: explicit name, then --workspace-folder, then the current dir.
func resolveExecTarget(cmd *ExecCmd, cwd string) ([]string, error) {
	if cmd.WorkspaceName != "" && (cmd.WorkspaceFolder != "" || cmd.ContainerID != "") {
		return nil, errFolderNameConflict
	}
	switch {
	case cmd.WorkspaceName != "":
		return []string{cmd.WorkspaceName}, nil
	case cmd.WorkspaceFolder != "":
		return []string{cmd.WorkspaceFolder}, nil
	default:
		return []string{cwd}, nil
	}
}

func (cmd *ExecCmd) validateRemoteEnv() error {
	for _, env := range cmd.RemoteEnv {
		parts := strings.SplitN(env, "=", 2)
		if len(parts) != 2 || parts[0] == "" {
			return fmt.Errorf("invalid remote-env value %q: must be KEY=VALUE format", env)
		}
	}
	return nil
}

func resolveUserEnvProbe(result *devcconfig.Result, cliOverride string) string {
	if cliOverride != "" {
		return cliOverride
	}
	if result != nil && result.MergedConfig != nil {
		return result.MergedConfig.UserEnvProbe
	}
	return ""
}

type execOpts struct {
	runtime workspace2.ContainerRuntime
	target  workspace2.ContainerTarget
	workdir string
	envMap  map[string]string
}

func (cmd *ExecCmd) execInContainer(ctx context.Context, opts execOpts, args []string) error {
	stdinIsTerminal := term.IsTerminal(
		int(os.Stdin.Fd()),
	) // #nosec G115 -- valid standard descriptor
	stdoutIsTerminal := term.IsTerminal(
		int(os.Stdout.Fd()),
	) // #nosec G115 -- valid standard descriptor
	stderrFD := os.Stderr.Fd()
	stderrIsTerminal := stderrFD <= math.MaxInt && term.IsTerminal(int(stderrFD))
	code, err := opts.runtime.Exec(ctx, workspace2.ExecRequest{
		Target:  opts.target,
		Workdir: opts.workdir,
		Env:     opts.envMap,
		Argv:    args,
		Stdin:   os.Stdin,
		Stdout:  os.Stdout,
		Stderr:  os.Stderr,
		TTY: stdinIsTerminal &&
			stdoutIsTerminal,
		LiveStdout: stdoutIsTerminal,
		LiveStderr: stderrIsTerminal,
	})
	if err != nil && code < 0 {
		return err
	}
	if code != 0 || err != nil {
		return &workspace2.CommandExitError{Code: code, Cause: err}
	}
	return nil
}
