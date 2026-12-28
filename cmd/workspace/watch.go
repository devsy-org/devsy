package workspace

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/devsy-org/devsy/cmd/agent"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/core"
	"github.com/devsy-org/devsy/internal/devcontainer"
	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/options"
	"github.com/devsy-org/devsy/internal/workspacejournal"
	"github.com/devsy-org/devsy/internal/workspacewatch"
	"github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
	"github.com/spf13/cobra"
)

const (
	watchRemoteInterval   = 30 * time.Second
	watchLocalInterval    = 5 * time.Second
	watchListenedInterval = 30 * time.Second
)

type WatchCmd struct {
	*flags.GlobalFlags

	ExitWithStdin bool
}

func NewWatchCmd(globalFlags *flags.GlobalFlags) *cobra.Command {
	cmd := &WatchCmd{GlobalFlags: globalFlags}
	watchCmd := &cobra.Command{
		Use:   "watch",
		Short: "Print workspace and agent task changes as they happen",
		Long: `Print one JSON object per line until stopped.

The stream starts with the current state of every local workspace, then a line
with kind "synced", then only what changes.`,
		Args: cobra.NoArgs,
		RunE: func(cobraCmd *cobra.Command, _ []string) error {
			return cmd.run(cobraCmd.Context(), os.Stdout)
		},
	}
	cliflags.Add(watchCmd,
		cliflags.Bool(&cmd.ExitWithStdin, "exit-with-stdin", false,
			"Stop when standard input closes"),
	)
	return watchCmd
}

func (cmd *WatchCmd) run(ctx context.Context, out io.Writer) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if cmd.ExitWithStdin {
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			cancel()
		}()
	}
	listener := workspacewatch.NewListener()
	defer listener.Close()
	source := &watchSource{
		cmd:      cmd,
		tasks:    agent.NewReader(cmd.GlobalFlags),
		listener: listener,
	}
	return workspacewatch.Stream{
		Source:  source,
		Changed: listener.Changed,
		Out:     out,
		Options: workspacewatch.DefaultOptions(),
	}.Run(ctx)
}

type watchSource struct {
	cmd      *WatchCmd
	tasks    agent.Reader
	journal  journalCache
	listener *workspacewatch.Listener
}

func (s *watchSource) Workspaces(ctx context.Context) ([]workspacewatch.Workspace, error) {
	devsyConfig, err := config.LoadConfig(s.cmd.Context, s.cmd.Provider)
	if err != nil {
		return nil, err
	}
	all, err := workspace2.ListLocalWorkspaces(devsyConfig.DefaultContext, true)
	if err != nil {
		return nil, err
	}
	operations, err := s.journal.latest()
	if err != nil {
		return nil, err
	}
	providers := map[string]*provider.ProviderConfig{}
	runtimes := map[string]workspacewatch.Runtime{}
	result := make([]workspacewatch.Workspace, 0, len(all))
	for _, ws := range all {
		name := ws.Provider.Name
		manifest, known := providers[name]
		if !known {
			manifest, _ = provider.LoadProviderConfig(devsyConfig.DefaultContext, name)
			providers[name] = manifest
		}
		item := watchWorkspace(devsyConfig, manifest, ws, runtimes)
		item.LastOperation = operations[ws.ID]
		stamp, err := json.Marshal([]any{ws.UID, name, ws.Machine, ws.Source})
		if err != nil {
			return nil, err
		}
		item.Stamp = string(stamp)
		result = append(result, item)
	}
	s.listener.Sync(ctx, runtimes)
	return result, nil
}

func watchWorkspace(
	cfg *config.Config,
	manifest *provider.ProviderConfig,
	ws *provider.Workspace,
	runtimes map[string]workspacewatch.Runtime,
) workspacewatch.Workspace {
	item := workspacewatch.Workspace{
		ID:        ws.ID,
		Context:   ws.Context,
		Provider:  ws.Provider.Name,
		RunnerID:  devcontainer.GetRunnerIDFromWorkspace(ws),
		Container: strings.TrimPrefix(ws.Source.Container, "/"),
	}
	var machine *provider.Machine
	if ws.Machine.ID != "" {
		var err error
		machine, err = provider.LoadMachineConfig(ws.Context, ws.Machine.ID)
		if err != nil {
			return item
		}
	}
	agentConfig := options.ResolveAgentConfig(cfg, manifest, ws, machine)
	item.Local = agentConfig.Local == config.BoolTrue
	if !item.Local || !agentConfig.IsDockerDriver() {
		return item
	}
	if runtime, ok := watchRuntime(manifest, agentConfig.Docker); ok {
		item.Containers = runtime.Key()
		runtimes[item.Containers] = runtime
	}
	return item
}

func (s *watchSource) Interval(ws workspacewatch.Workspace) time.Duration {
	switch {
	case !ws.Local:
		return watchRemoteInterval
	case s.listener.Listening(ws.Containers):
		return watchListenedInterval
	}
	return watchLocalInterval
}

func (s *watchSource) State(ctx context.Context, ws workspacewatch.Workspace) (string, error) {
	devsyConfig, err := config.LoadConfig(ws.Context, s.cmd.Provider)
	if err != nil {
		return "", err
	}
	workspaceClient, err := workspace2.OpenLocal(devsyConfig, ws.ID)
	if err != nil {
		return "", err
	}
	state, err := workspaceClient.Status(ctx, client.StatusOptions{ContainerStatus: true})
	if err != nil {
		return "", err
	}
	return string(state), nil
}

func (s *watchSource) Tasks(ctx context.Context, ws workspacewatch.Workspace) workspacewatch.Tasks {
	views, err := s.tasks.Tasks(ctx, ws.Context, ws.ID)
	if err != nil {
		return unreachable(ws.ID, err.Error())
	}
	result := workspacewatch.Tasks{}
	for _, view := range views {
		result.Items = append(result.Items, view)
		result.Active = result.Active || (view.State != nil && view.Active())
	}
	return result
}

func (s *watchSource) Stopped(id string) workspacewatch.Tasks {
	return unreachable(id, fmt.Sprintf("workspace %s is not running", id))
}

func watchRuntime(
	manifest *provider.ProviderConfig,
	resolved provider.ProviderDockerDriverConfig,
) (workspacewatch.Runtime, bool) {
	original := manifest.Agent.Docker
	elevation := watchDockerValue(resolved.Elevation, original.Elevation)
	if elevation != "" && elevation != "none" {
		return workspacewatch.Runtime{}, false
	}
	runtime := workspacewatch.Runtime{Command: watchDockerValue(resolved.Path, original.Path)}
	if runtime.Command == "" {
		runtime.Command = workspace2.DefaultDockerCommand
	}
	for key, value := range resolved.Env {
		if value = watchDockerValue(value, original.Env[key]); value != "" {
			runtime.Env = append(runtime.Env, key+"="+value)
		}
	}
	slices.Sort(runtime.Env)
	return runtime, true
}

func watchDockerValue(resolved, original string) string {
	if resolved == original {
		return os.ExpandEnv(resolved)
	}
	return resolved
}

func unreachable(id, reason string) workspacewatch.Tasks {
	return workspacewatch.Tasks{Items: []any{
		agent.View{Workspace: id, Unreachable: reason},
	}}
}

type journalCache struct {
	stamp      string
	operations map[string]*client.OperationSummary
}

func (c *journalCache) latest() (map[string]*client.OperationSummary, error) {
	dir, err := workspacejournal.DefaultDir()
	if err != nil {
		return nil, err
	}
	stamp, err := workspacejournal.Stamp(dir)
	if err != nil {
		return nil, err
	}
	if c.operations != nil && stamp == c.stamp {
		return c.operations, nil
	}
	events, err := workspacejournal.LatestByWorkspace(dir)
	if err != nil {
		return nil, err
	}
	c.stamp, c.operations = stamp, core.Operations(events)
	return c.operations, nil
}
