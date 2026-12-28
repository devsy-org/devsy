package workspace

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/devsy-org/devsy/cmd/agent"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/internal/workspacejournal"
	"github.com/devsy-org/devsy/internal/workspacewatch"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

const (
	watchFixtureProvider = "fixture"
	watchFixtureID       = "app"
	watchOtherContext    = "other"
	watchTestWindows     = "windows"
)

func setupWatch(t *testing.T) (*watchSource, *config.Config) {
	t.Helper()
	t.Setenv("DEVSY_HOME", t.TempDir())
	cfg, err := config.LoadConfig("", "")
	require.NoError(t, err)
	listener := workspacewatch.NewListener()
	t.Cleanup(listener.Close)
	globalFlags := &flags.GlobalFlags{}
	return &watchSource{
		cmd:      &WatchCmd{GlobalFlags: globalFlags},
		tasks:    agent.NewReader(globalFlags),
		listener: listener,
	}, cfg
}

func saveWatchedWorkspace(t *testing.T, contextName string, ws provider.Workspace) {
	t.Helper()
	ws.Context, ws.UID = contextName, ws.ID
	if ws.Provider.Name == "" {
		ws.Provider.Name = watchFixtureProvider
	}
	require.NoError(t, provider.SaveWorkspaceConfig(&ws))
}

func saveWatchProvider(t *testing.T, contextName, state string) {
	t.Helper()
	require.NoError(t, provider.SaveProviderConfig(contextName, &provider.ProviderConfig{
		Name: watchFixtureProvider,
		Exec: provider.ProviderCommands{Command: []string{"sh", "-c", "echo " + state}},
	}))
}

func TestWatchChecksTheListedContext(t *testing.T) {
	if runtime.GOOS == watchTestWindows {
		t.Skip("requires sh")
	}
	source, cfg := setupWatch(t)
	saveWatchedWorkspace(t, cfg.DefaultContext, provider.Workspace{ID: watchFixtureID})
	saveWatchProvider(t, cfg.DefaultContext, "Stopped")
	saveWatchedWorkspace(t, watchOtherContext, provider.Workspace{ID: watchFixtureID})
	saveWatchProvider(t, watchOtherContext, "Running")
	listed, err := source.Workspaces(t.Context())
	require.NoError(t, err)
	require.Len(t, listed, 1)
	cfg.DefaultContext = watchOtherContext
	cfg.Contexts[watchOtherContext] = &config.ContextConfig{}
	require.NoError(t, config.SaveConfig(cfg))

	state, err := source.State(t.Context(), listed[0])
	require.NoError(t, err)
	require.Equal(t, "Stopped", state)
}

func TestWatchDoesNotReconcileAnUnrelatedPlatformWorkspace(t *testing.T) {
	if runtime.GOOS == watchTestWindows {
		t.Skip("requires sh")
	}
	source, cfg := setupWatch(t)
	contextName := cfg.DefaultContext
	noop := []string{"sh", "-c", ":"}
	cfg.Contexts[contextName].Providers["platform"] = &config.ProviderConfig{Initialized: true}
	require.NoError(t, config.SaveConfig(cfg))
	require.NoError(t, provider.SaveProviderConfig(contextName, &provider.ProviderConfig{
		Name: "platform",
		Exec: provider.ProviderCommands{Proxy: &provider.ProxyCommands{
			Status: noop, Stop: noop, Delete: noop, Ssh: noop, Up: noop,
			List: provider.ListProxyCommands{Workspaces: []string{"sh", "-c", "echo '[]'"}},
		}},
	}))
	ssh := filepath.Join(t.TempDir(), "ssh-config")
	const sshContents = "Host cached.devsy\n  HostName fixture\n"
	require.NoError(t, os.WriteFile(ssh, []byte(sshContents), 0o600))
	saveWatchedWorkspace(t, contextName, provider.Workspace{
		ID: "cached", Provider: provider.WorkspaceProviderConfig{Name: "platform"},
		Platform: &provider.PlatformMetadata{}, SSHConfigPath: ssh, SSHConfigIncludePath: ssh,
	})
	saveWatchProvider(t, contextName, "Stopped")
	saveWatchedWorkspace(t, contextName, provider.Workspace{ID: watchFixtureID})
	listed, err := source.Workspaces(t.Context())
	require.NoError(t, err)
	require.Len(t, listed, 1)

	state, err := source.State(t.Context(), listed[0])
	require.NoError(t, err)
	require.Equal(t, "Stopped", state)
	_, err = provider.LoadWorkspaceConfig(contextName, "cached")
	require.NoError(t, err)
	contents, err := os.ReadFile(ssh) // #nosec G304 -- Read an owned test fixture.
	require.NoError(t, err)
	require.Equal(t, sshContents, string(contents))
}

func TestWatchReadsTasksFromTheListedContext(t *testing.T) {
	if runtime.GOOS == watchTestWindows {
		t.Skip("requires sh")
	}
	source, cfg := setupWatch(t)
	first := cfg.DefaultContext
	script := filepath.Join(t.TempDir(), "docker")
	writeWatchRuntime(t, script, `#!/bin/sh
case "$1" in
  ps) echo fixture ;;
  inspect) echo '[{"Id":"fixture","State":{"Status":"running"}}]' ;;
  exec)
    case "$*" in
      *"sh -s") printf 'DEVSY-AGENT-TASK/1 {"tasks":[{"name":"%s","status":"running"}]}\n' "$DOCKER_HOST" ;;
    esac
    ;;
esac
`)
	for _, contextName := range []string{first, watchOtherContext} {
		manifest := &provider.ProviderConfig{
			Name: watchFixtureProvider,
			Exec: provider.ProviderCommands{Command: []string{"sh", "-c", ":"}},
		}
		manifest.Agent.Local = config.BoolTrue
		manifest.Agent.Docker.Path = script
		manifest.Agent.Docker.Env = map[string]string{dockerHostOption: "${DOCKER_HOST}"}
		require.NoError(t, provider.SaveProviderConfig(contextName, manifest))
		saveWatchedWorkspace(t, contextName, provider.Workspace{
			ID: watchFixtureID,
			Provider: provider.WorkspaceProviderConfig{Options: map[string]config.OptionValue{
				dockerHostOption: {Value: "unix:///" + contextName + ".sock"},
			}},
		})
	}
	listed, err := source.Workspaces(t.Context())
	require.NoError(t, err)
	require.Len(t, listed, 1)
	cfg.DefaultContext = watchOtherContext
	cfg.Contexts[watchOtherContext] = &config.ContextConfig{}
	require.NoError(t, config.SaveConfig(cfg))
	tasks := source.Tasks(t.Context(), listed[0])
	require.Len(t, tasks.Items, 1)
	view, ok := tasks.Items[0].(agent.View)
	require.True(t, ok)
	require.Empty(t, view.Unreachable)
	require.Equal(t, "unix:///"+first+".sock", view.Name)
}

func TestWatchUsesEachWorkspacesDockerEndpoint(t *testing.T) {
	if runtime.GOOS == watchTestWindows {
		t.Skip("requires sh")
	}
	source, cfg := setupWatch(t)
	contextName := cfg.DefaultContext
	p := &provider.ProviderConfig{
		Name: watchFixtureProvider,
		Exec: provider.ProviderCommands{Command: []string{"sh", "-c", ":"}},
	}
	p.Agent.Local = config.BoolTrue
	p.Agent.Docker.Path = "/usr/bin/false"
	p.Agent.Docker.Env = map[string]string{dockerHostOption: "${DOCKER_HOST}"}
	require.NoError(t, provider.SaveProviderConfig(contextName, p))
	providerState := &config.ProviderConfig{Options: map[string]config.OptionValue{
		dockerHostOption: {Value: "unix:///fixture-default.sock"},
	}}
	cfg.Contexts[contextName].Providers[watchFixtureProvider] = providerState
	require.NoError(t, config.SaveConfig(cfg))
	saveWatchedWorkspace(t, contextName, provider.Workspace{ID: "a"})
	saveWatchedWorkspace(t, contextName, provider.Workspace{
		ID: "b",
		Provider: provider.WorkspaceProviderConfig{Options: map[string]config.OptionValue{
			dockerHostOption: {Value: "unix:///fixture-b.sock"},
		}},
	})
	listed, err := source.Workspaces(t.Context())
	require.NoError(t, err)
	require.Len(t, listed, 2)
	require.Contains(t, listed[0].Containers, "DOCKER_HOST=unix:///fixture-default.sock")
	require.Contains(t, listed[1].Containers, "DOCKER_HOST=unix:///fixture-b.sock")
	providerState.Options[dockerHostOption] = config.OptionValue{Value: "unix:///fixture-new.sock"}
	require.NoError(t, config.SaveConfig(cfg))
	updated, err := source.Workspaces(t.Context())
	require.NoError(t, err)
	require.Contains(t, updated[0].Containers, "DOCKER_HOST=unix:///fixture-new.sock")
	require.Equal(t, listed[1].Containers, updated[1].Containers)
}

func TestWatchShutdown(t *testing.T) {
	if runtime.GOOS == watchTestWindows {
		t.Skip("requires sh and ps")
	}
	for _, mode := range []string{"stdin", "signal"} {
		t.Run(mode, func(t *testing.T) {
			dir := watchShutdownFixture(t)
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			cmd := exec.CommandContext( // #nosec G204 G702 -- Re-run this test binary.
				ctx, os.Args[0], "-test.run=^TestWatchProcessFixture$",
			)
			cmd.Stderr = os.Stderr
			stdin, err := cmd.StdinPipe()
			require.NoError(t, err)
			defer func() { _ = stdin.Close() }()
			require.NoError(t, cmd.Start())
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()

			events := watchFixturePID(t, filepath.Join(dir, "events"))
			task := watchFixturePID(t, filepath.Join(dir, "task"))
			if mode == "stdin" {
				require.NoError(t, stdin.Close())
			} else {
				require.NoError(t, cmd.Process.Signal(syscall.SIGTERM))
			}
			require.NoError(t, <-done)
			for _, id := range []string{events, task} {
				probe := exec.CommandContext(
					ctx,
					"ps",
					"-o",
					"stat=",
					"-p",
					id,
				) // #nosec G204 -- Inspect fixture PIDs.
				output, _ := probe.Output()
				require.Empty(
					t,
					strings.TrimSpace(string(output)),
					"watch child %s is still present",
					id,
				)
			}
		})
	}
}

func watchShutdownFixture(t *testing.T) string {
	t.Helper()
	_, cfg := setupWatch(t)
	dir := t.TempDir()
	t.Setenv("WATCH_FIXTURE", dir)
	script := filepath.Join(dir, "docker")
	writeWatchRuntime(t, script, `#!/bin/sh
case "$1" in
  ps) echo fixture ;;
  inspect) echo '[{"Id":"fixture","State":{"Status":"running"}}]' ;;
  events) echo "$$" > "$WATCH_FIXTURE/events"; exec sleep 10 ;;
  exec)
    case "$*" in
      *"sh -s") echo "$$" > "$WATCH_FIXTURE/task"; exec sleep 10 ;;
    esac
    ;;
esac
`)
	manifest := &provider.ProviderConfig{
		Name: watchFixtureProvider,
		Exec: provider.ProviderCommands{Command: []string{"sh", "-c", "echo Running"}},
	}
	manifest.Agent.Local = config.BoolTrue
	manifest.Agent.Docker.Path = script
	require.NoError(t, provider.SaveProviderConfig(cfg.DefaultContext, manifest))
	saveWatchedWorkspace(t, cfg.DefaultContext, provider.Workspace{ID: watchFixtureID})
	return dir
}

func TestWatchProcessFixture(t *testing.T) {
	if os.Getenv("WATCH_FIXTURE") == "" {
		t.Skip("watch subprocess fixture")
	}
	cmd := WatchCmd{GlobalFlags: &flags.GlobalFlags{}, ExitWithStdin: true}
	require.NoError(t, cmd.run(t.Context(), io.Discard))
}

func watchFixturePID(t *testing.T, path string) string {
	t.Helper()
	var pid string
	require.Eventually(t, func() bool {
		data, err := os.ReadFile(path) // #nosec G304 -- Read an owned test fixture.
		pid = strings.TrimSpace(string(data))
		return err == nil && pid != ""
	}, 2*time.Second, 10*time.Millisecond)
	return pid
}

func writeWatchRuntime(t *testing.T, path, script string) {
	t.Helper()
	require.NoError(
		t,
		os.WriteFile(path, []byte(script), 0o700),
	) // #nosec G306 -- The test must execute the fixture.
}

func TestWatchKeepsIdleWorkspaceOperationAfterUnrelatedTraffic(t *testing.T) {
	_, _ = setupWatch(t)
	dir, err := workspacejournal.DefaultDir()
	require.NoError(t, err)
	journal, err := workspacejournal.New(workspacejournal.Options{Dir: dir})
	require.NoError(t, err)
	require.NoError(t, journal.Append("idle", status.Event{
		Pipeline: status.PipelineWorkspaceUp,
		Phase:    status.PhaseReady,
		State:    status.StateSucceeded,
	}))
	file, err := os.Create(
		filepath.Join(dir, "events-000002.ndjson"),
	) // #nosec G304 -- Create a test journal.
	require.NoError(t, err)
	t.Cleanup(func() { _ = file.Close() })
	writer := bufio.NewWriter(file)
	encoder := json.NewEncoder(writer)
	for range workspacejournal.MaxLimit {
		require.NoError(t, encoder.Encode(workspacejournal.Event{
			SchemaVersion: workspacejournal.SchemaVersion,
			Timestamp:     time.Now(),
			WorkspaceID:   "busy",
			Pipeline:      status.PipelineWorkspaceUp,
			Phase:         status.PhaseStartingContainer,
			State:         status.StateStarted,
		}))
	}
	require.NoError(t, writer.Flush())
	require.NoError(t, file.Close())

	var cache journalCache
	operations, err := cache.latest()
	require.NoError(t, err)
	require.Contains(t, operations, "idle")
	require.Equal(t, string(status.StateSucceeded), operations["idle"].State)
}
