package agentcontainer

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	agentd "github.com/devsy-org/devsy/internal/daemon/agent"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/sharedfile"
	config2 "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/spf13/cobra"
	"golang.org/x/sync/errgroup"
)

const RootDir = config2.ContainerDataDir

type DaemonCmd struct {
	Config *agentd.DaemonConfig
}

// NewDaemonCmd creates the merged daemon command.
func NewDaemonCmd() *cobra.Command {
	cmd := &DaemonCmd{
		Config: &agentd.DaemonConfig{},
	}
	daemonCmd := &cobra.Command{
		Use:   "daemon",
		Short: "Monitors container activity and enforces the inactivity timeout",
		Args:  cobra.NoArgs,
		RunE:  cmd.Run,
	}
	cliflags.Add(
		daemonCmd,
		cliflags.String(
			&cmd.Config.Timeout,
			names.Timeout,
			"",
			"The timeout to stop the container after",
		),
		cliflags.String(
			&cmd.Config.ShutdownAction,
			names.ShutdownAction,
			"",
			"The shutdown action (none, stopContainer, or stopCompose)",
		),
	)
	return daemonCmd
}

func (cmd *DaemonCmd) Run(c *cobra.Command, args []string) error {
	if err := cmd.loadConfig(); err != nil {
		return err
	}

	timeoutDuration, err := cmd.setupTimeout()
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(c.Context(), os.Interrupt, syscall.SIGTERM)

	g, ctx := errgroup.WithContext(ctx)
	if err := cmd.startDaemonTasks(ctx, g, timeoutDuration); err != nil {
		stop()
		return err
	}

	err = g.Wait()
	stop() // Restore default signal handling before exiting.
	os.Exit(daemonExitCode(err))
	return nil // Unreachable but needed.
}

// daemonExitCode maps the task group result to a process exit code. Inactivity
// expiry is the normal way a managed container stops, not a failure.
func daemonExitCode(err error) int {
	switch {
	case err == nil:
		return 0
	case errors.Is(err, agentd.ErrInactivityExpired):
		log.Infof("inactivity timeout reached, daemon exiting")
		return 0
	default:
		log.Errorf("daemon error: %v", err)
		return 1
	}
}

func (cmd *DaemonCmd) setupTimeout() (time.Duration, error) {
	if cmd.Config.Timeout == "" {
		return 0, nil
	}

	timeoutDuration, err := time.ParseDuration(cmd.Config.Timeout)
	if err != nil {
		return 0, fmt.Errorf("failed to parse timeout duration: %w", err)
	}
	if timeoutDuration > 0 {
		if err := sharedfile.EnsureMode(config2.ContainerActivityFile, 0o666); err != nil {
			return 0, fmt.Errorf("failed to ensure activity file: %w", err)
		}
	}

	return timeoutDuration, nil
}

func (cmd *DaemonCmd) startDaemonTasks(
	ctx context.Context,
	g *errgroup.Group,
	timeoutDuration time.Duration,
) error {
	var tasksStarted bool

	// Start process reaper only when this process really is the init process of
	// its PID namespace; otherwise it would steal other processes' children.
	if os.Getpid() == 1 {
		g.Go(func() error {
			agentd.RunProcessReaper(ctx)
			return nil
		})
	}

	if cmd.Config.Timeout == "" && !cmd.Config.Lifecycle.Managed() {
		g.Go(func() error {
			return agentd.DefaultIdleStop().Watch(ctx)
		})
		return nil
	}

	loop, err := cmd.newLifecycleLoop(timeoutDuration)
	if err != nil {
		return err
	}
	if loop != nil {
		tasksStarted = true
		g.Go(func() error {
			return loop.Run(ctx)
		})
	}

	// In case no task is configured, just wait indefinitely.
	if !tasksStarted {
		g.Go(func() error {
			<-ctx.Done()
			return nil
		})
	}
	return nil
}

// newLifecycleLoop builds the inactivity loop. A managed daemon starts unarmed
// and waits for setup; any other daemon with a timeout is armed immediately.
func (cmd *DaemonCmd) newLifecycleLoop(timeout time.Duration) (*agentd.LifecycleLoop, error) {
	monitor := &agentd.LifecycleMonitor{}
	loop := &agentd.LifecycleLoop{Monitor: monitor, ActivityPath: config2.ContainerActivityFile}
	enabled := timeout > 0 && cmd.Config.ShutdownAction != config.ShutdownActionNone

	if !cmd.Config.Lifecycle.Managed() {
		if !enabled {
			return nil, nil
		}
		monitor.ArmNow(timeout, time.Now())
		return loop, nil
	}

	owner, err := agentd.NewLifecycleOwner(config2.ContainerLifecycleDir)
	if err != nil {
		return nil, fmt.Errorf("publish container lifecycle owner: %w", err)
	}
	if err := sharedfile.EnsureMode(config2.ContainerActivityFile, 0o666); err != nil {
		_ = owner.Close()
		return nil, fmt.Errorf("ensure activity file: %w", err)
	}
	loop.Owner = owner
	if enabled && !cmd.Config.Lifecycle.SetupArmsTimer {
		monitor.ArmNow(timeout, time.Now())
	}
	return loop, nil
}

// loadConfig loads the daemon configuration from base64-encoded JSON.
// If a CLI-provided timeout exists, it will override the timeout in the config.
func (cmd *DaemonCmd) loadConfig() error {
	cfg, err := agentd.LoadContainerDaemonConfig()
	if err != nil {
		return err
	}
	if cfg == nil {
		return nil
	}
	if cmd.Config.Timeout != "" {
		cfg.Timeout = cmd.Config.Timeout
	}
	if cmd.Config.ShutdownAction != "" {
		cfg.ShutdownAction = cmd.Config.ShutdownAction
	}
	cmd.Config = cfg
	return nil
}
