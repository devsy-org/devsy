package cmdinternal

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/agentworkspace"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/docker"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/trust"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/encoding"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/spf13/cobra"
)

// containerRootUser is the user to use when running commands inside the container that
// require root privileges.
const containerRootUser = "root"

// sighupExitGrace is the grace period after SIGHUP before os.Exit(0) is
// called, to avoid orphaning any processes that ignore context cancellation.
const sighupExitGrace = 5 * time.Second

var findDevContainerTimeout = 30 * time.Second

// ContainerTunnelCmd holds the container-tunnel cmd flags.
type ContainerTunnelCmd struct {
	*flags.GlobalFlags

	WorkspaceInfo   string
	User            string
	RequireExisting bool
	RequireRunning  bool
	workspaceExec   bool
}

// NewContainerTunnelCmd creates the container-tunnel command, which brings a
// workspace's devcontainer up if needed and then bridges an SSH tunnel into
// it over the calling process's stdio.
func NewContainerTunnelCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &ContainerTunnelCmd{
		GlobalFlags: globalFlags,
	}
	containerTunnelCmd := &cobra.Command{
		Use:   "container-tunnel",
		Short: "Starts a new container ssh tunnel",
		Args:  cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return cmd.Run(cobraCmd.Context())
		},
	}

	cliflags.Add(containerTunnelCmd,
		cliflags.String(&cmd.User, names.User, "", "The user to create the tunnel with"),
		cliflags.String(&cmd.WorkspaceInfo, names.WorkspaceInfo, "", "The workspace info"),
	)
	cliflags.Add(containerTunnelCmd,
		cliflags.Bool(&cmd.RequireExisting, names.RequireExisting, false,
			"Resume the existing container only; fail instead of creating or recreating it"),
		cliflags.Bool(&cmd.RequireRunning, names.RequireRunning, false,
			"Fail instead of starting a container that is not running"),
		cliflags.Bool(&cmd.workspaceExec, names.WorkspaceExec, false,
			"Use workspace exec credential handling"),
	)
	_ = containerTunnelCmd.MarkFlagRequired(names.WorkspaceInfo)
	_ = containerTunnelCmd.Flags().MarkHidden(names.WorkspaceExec)
	return containerTunnelCmd
}

// Run brings the workspace's devcontainer to a running state and then
// blocks bridging an SSH tunnel into it, until the tunnel closes or cobraCtx
// is cancelled.
func (cmd *ContainerTunnelCmd) Run(cobraCtx context.Context) error {
	ctx, cancel := context.WithCancel(cobraCtx)
	defer cancel()

	stopSighupWatch := watchForSighup(cancel)
	defer stopSighupWatch()

	shouldExit, workspaceInfo, err := agent.WriteWorkspaceInfo(cmd.WorkspaceInfo)
	if err != nil {
		return fmt.Errorf("write workspace info: %w", err)
	}
	if shouldExit {
		return nil
	}

	if _, err := agentworkspace.InitContentFolder(ctx, workspaceInfo); err != nil {
		return fmt.Errorf("init content folder: %w", err)
	}

	runner, err := agentworkspace.CreateRunner(ctx, workspaceInfo)
	if err != nil {
		return fmt.Errorf("create runner: %w", err)
	}

	if err := cmd.ensureDevContainer(ctx, workspaceInfo, runner); err != nil {
		return err
	}

	requireRunning := cmd.RequireRunning && enforcesRequireRunning(workspaceInfo.Agent)
	return agent.Tunnel(ctx, agent.TunnelOptions{
		Exec: func(ctx context.Context, req agent.ExecRequest) error {
			commandErr := runner.Command(ctx, devcontainer.CommandParams{
				User:           req.User,
				Command:        req.Command,
				Stdin:          req.Stdin,
				Stdout:         req.Stdout,
				Stderr:         req.Stderr,
				RawStdout:      true,
				RequireRunning: requireRunning,
			})
			if requireRunning && errors.Is(commandErr, driver.ErrNotRunning) {
				return stoppedExecError{commandErr}
			}
			return commandErr
		},
		RuntimeHealthCheck: containerRuntimeHealthCheck(workspaceInfo),
		WorkspaceExec:      cmd.workspaceExec,
		User:               cmd.User,
		Stdin:              os.Stdin,
		Stdout:             os.Stdout,
		Stderr:             os.Stderr,
		Timeout:            workspaceInfo.InjectTimeout,
		RemoteAgentPath:    workspaceInfo.Agent.ContainerInstallPath(),
		DownloadURL:        workspaceInfo.Agent.DownloadURL,
	})
}

func enforcesRequireRunning(agentConfig provider2.ProviderAgentConfig) bool {
	return agentConfig.IsDockerDriver() || agentConfig.Driver == provider2.AppleDriver
}

type stoppedExecError struct{ error }

func (e stoppedExecError) Unwrap() []error {
	return []error{clierr.ErrWorkspaceNotRunning, docker.ErrContainerTerminal, e.error}
}

func (cmd *ContainerTunnelCmd) ensureDevContainer(
	ctx context.Context,
	workspaceInfo *provider2.AgentWorkspaceInfo,
	runner devcontainer.Runner,
) error {
	if !cmd.RequireRunning {
		return startDevContainer(ctx, workspaceInfo, runner, cmd.RequireExisting)
	}
	containerDetails, err := findDevContainer(ctx, runner)
	if err != nil {
		return err
	}
	if !isRunning(containerDetails) {
		return clierr.ErrWorkspaceNotRunning
	}
	return nil
}

func containerRuntimeHealthCheck(info *provider2.AgentWorkspaceInfo) func(context.Context) error {
	if info.Agent.Driver != "" && info.Agent.Driver != provider2.DockerDriver {
		return nil
	}
	path := info.Agent.Docker.Path
	if path == "" {
		path = "docker"
	}
	var environment []string
	for name, value := range info.Agent.Docker.Env {
		environment = append(environment, name+"="+value)
	}
	helper := &docker.DockerHelper{DockerCommand: path, Environment: environment}
	return helper.CheckRuntimeHealth
}

// watchForSighup cancels on SIGHUP (the SSH channel driving this process
// closed) so in-flight commands are killed instead of orphaned, then falls
// back to os.Exit(0) if something still ignores cancellation.
func watchForSighup(cancel context.CancelFunc) (stop func()) {
	done := make(chan struct{})
	sigs := make(chan os.Signal, 1)
	signal.Notify(sigs, syscall.SIGHUP)

	go func() {
		select {
		case <-done:
			return
		case <-sigs:
			cancel()
		}
		select {
		case <-done:
		case <-time.After(sighupExitGrace):
			os.Exit(0)
		}
	}()

	return func() {
		signal.Stop(sigs)
		close(done)
	}
}

// startDevContainer ensures workspaceConfig's devcontainer is up and, for
// legacy UIDs, that its result file is readable, (re)starting the container
// when either check fails. With requireExisting a missing container is an
// error and the restart may not recreate it.
func startDevContainer(
	ctx context.Context,
	workspaceConfig *provider2.AgentWorkspaceInfo,
	runner devcontainer.Runner,
	requireExisting bool,
) error {
	containerDetails, err := findDevContainer(ctx, runner)
	if err != nil {
		return err
	}
	if containerDetails == nil && requireExisting {
		return fmt.Errorf(
			"%w: the workspace container does not exist", devcontainer.ErrRequireExistingViolated,
		)
	}

	if !isRunning(containerDetails) {
		if err := startContainer(ctx, runner, workspaceConfig, requireExisting); err != nil {
			return fmt.Errorf("start container: %w", err)
		}
		return nil
	}

	if lacksDevContainerResult(ctx, workspaceConfig, runner) {
		if err := startContainer(ctx, runner, workspaceConfig, requireExisting); err != nil {
			return fmt.Errorf("restart container after missing devcontainer result: %w", err)
		}
	}

	return nil
}

func isRunning(details *config.ContainerDetails) bool {
	return details != nil && details.State.Status == config.ContainerStatusRunning
}

func findDevContainer(
	ctx context.Context,
	runner devcontainer.Runner,
) (*config.ContainerDetails, error) {
	findCtx, cancel := context.WithTimeout(ctx, findDevContainerTimeout)
	defer cancel()

	containerDetails, err := runner.Find(findCtx)
	if err != nil {
		return nil, fmt.Errorf("find devcontainer: %w", err)
	}
	return containerDetails, nil
}

func lacksDevContainerResult(
	ctx context.Context,
	workspaceConfig *provider2.AgentWorkspaceInfo,
	runner devcontainer.Runner,
) bool {
	return encoding.IsLegacyUID(workspaceConfig.Workspace.UID) &&
		!hasDevContainerResult(ctx, runner)
}

func withTrustHint(err error, workspaceConfig *provider2.AgentWorkspaceInfo) error {
	if _, untrusted := errors.AsType[*trust.UntrustedError](err); !untrusted {
		return err
	}
	return fmt.Errorf(
		"%w. Devsy did not start it. If you trust this source, run `devsy trust add %s`",
		err,
		shellescape.Quote(trust.Key(workspaceConfig.Workspace.Source)),
	)
}

// hasDevContainerResult reports whether the devcontainer result file is
// readable inside the running container.
func hasDevContainerResult(ctx context.Context, runner devcontainer.Runner) bool {
	var buf bytes.Buffer
	err := runner.Command(ctx, devcontainer.CommandParams{
		User:    containerRootUser,
		Command: pkgconfig.ReadDevContainerResultCommand(),
		Stdout:  &buf,
		Stderr:  &buf,
	})
	return err == nil
}

// startContainer runs the devcontainer's full up workflow, skipping the
// image build, to bring the container to a running state.
func startContainer(
	ctx context.Context,
	runner devcontainer.Runner,
	workspaceConfig *provider2.AgentWorkspaceInfo,
	requireExisting bool,
) error {
	log.Debug("starting container")
	if _, err := runner.Up(
		ctx,
		devcontainer.UpOptions{
			HostTrust:       workspaceConfig.CLIOptions.HostTrust,
			NoBuild:         true,
			RequireExisting: requireExisting,
		},
		workspaceConfig.InjectTimeout,
		status.Nop(),
	); err != nil {
		return fmt.Errorf("up devcontainer: %w", withTrustHint(err, workspaceConfig))
	}
	log.Debug("started container")
	return nil
}
