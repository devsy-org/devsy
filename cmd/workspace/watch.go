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
	cliflags "github.com/devsy-org/devsy/internal/flags"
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
	source := &watchSource{
		cmd:   cmd,
		tasks: agent.NewReader(cmd.GlobalFlags),
		listening: func(runtime workspacewatch.Runtime) {
			listener.Listen(ctx, runtime)
		},
		isListening: listener.Listening,
	}
	return workspacewatch.Stream{
		Source:  source,
		Changed: listener.Changed,
		Out:     out,
		Options: workspacewatch.DefaultOptions(),
	}.Run(ctx)
}

type watchSource struct {
	cmd         *WatchCmd
	tasks       agent.Reader
	journal     journalCache
	listening   func(workspacewatch.Runtime)
	isListening func(string) bool
}

func (s *watchSource) Workspaces(_ context.Context) ([]workspacewatch.Workspace, error) {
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
	runtimes := map[string]string{}
	result := make([]workspacewatch.Workspace, 0, len(all))
	for _, ws := range all {
		name := ws.Provider.Name
		runtime, known := runtimes[name]
		if !known {
			runtime = s.listen(devsyConfig, name)
			runtimes[name] = runtime
		}
		item := workspacewatch.Workspace{
			ID:            ws.ID,
			Context:       ws.Context,
			Provider:      name,
			LastOperation: operations[ws.ID],
			Containers:    runtime,
		}
		stamp, err := json.Marshal([]any{
			item.Context, name, ws.Machine, ws.Source, item.LastOperation,
		})
		if err != nil {
			return nil, err
		}
		item.Stamp = string(stamp)
		result = append(result, item)
	}
	return result, nil
}

func (s *watchSource) Interval(ws workspacewatch.Workspace) time.Duration {
	switch {
	case ws.Containers == "":
		return watchRemoteInterval
	case s.isListening(ws.Containers):
		return watchListenedInterval
	}
	return watchLocalInterval
}

func (s *watchSource) State(ctx context.Context, id string) (string, error) {
	devsyConfig, err := config.LoadConfig(s.cmd.Context, s.cmd.Provider)
	if err != nil {
		return "", err
	}
	workspaceClient, err := core.Open(ctx, devsyConfig, id, s.cmd.Owner)
	if err != nil {
		return "", err
	}
	status, err := core.Status(ctx, workspaceClient, core.StatusOptions{
		ContainerStatus: true,
	})
	if err != nil {
		return "", err
	}
	return status.State, nil
}

func (s *watchSource) Tasks(ctx context.Context, id string) workspacewatch.Tasks {
	views, err := s.tasks.Tasks(ctx, id)
	if err != nil {
		return unreachable(id, err.Error())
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

func (s *watchSource) listen(devsyConfig *config.Config, name string) string {
	providerConfig, err := provider.LoadProviderConfig(devsyConfig.DefaultContext, name)
	if err != nil || providerConfig.Agent.Local != config.BoolTrue {
		return ""
	}
	if driver := providerConfig.Agent.Driver; driver != "" && driver != provider.DockerDriver {
		return "local"
	}
	options := devsyConfig.ProviderOptions(name)
	runtime := workspacewatch.Runtime{
		Command: expandOption(providerConfig.Agent.Docker.Path, options),
	}
	if runtime.Command == "" {
		runtime.Command = workspace2.DefaultDockerCommand
	}
	for key, value := range providerConfig.Agent.Docker.Env {
		if expanded := expandOption(value, options); expanded != "" {
			runtime.Env = append(runtime.Env, key+"="+expanded)
		}
	}
	slices.Sort(runtime.Env)
	s.listening(runtime)
	return runtime.Key()
}

func expandOption(value string, options map[string]config.OptionValue) string {
	return strings.TrimSpace(os.Expand(value, func(key string) string {
		if option, ok := options[key]; ok && option.Value != "" {
			return option.Value
		}
		return os.Getenv(key)
	}))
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
	events, err := workspacejournal.Read(dir, "", workspacejournal.MaxLimit)
	if err != nil {
		return nil, err
	}
	c.stamp, c.operations = stamp, core.Operations(events)
	return c.operations, nil
}
