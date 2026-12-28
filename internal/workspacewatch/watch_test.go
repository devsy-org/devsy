package workspacewatch

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testRuntimeKey = "docker"

type fakeSource struct {
	mu         sync.Mutex
	workspaces []Workspace
	states     map[string]string
	failure    error
	tasks      Tasks
}

func (f *fakeSource) Workspaces(context.Context) ([]Workspace, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]Workspace{}, f.workspaces...), nil
}

func (f *fakeSource) State(_ context.Context, ws Workspace) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.states[ws.ID], f.failure
}

func (f *fakeSource) Tasks(context.Context, Workspace) Tasks {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.tasks
}

func (f *fakeSource) Stopped(string) Tasks { return Tasks{} }

func (f *fakeSource) Interval(Workspace) time.Duration { return time.Hour }

func (f *fakeSource) set(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

type line struct {
	Kind      string  `json:"kind"`
	ID        string  `json:"id"`
	Context   string  `json:"context"`
	Workspace any     `json:"workspace"`
	Tasks     []any   `json:"tasks"`
	Version   float64 `json:"schemaVersion"`
}

type stream struct {
	t       *testing.T
	lines   chan line
	changed chan ContainerEvent
}

func start(t *testing.T, source Source) *stream {
	t.Helper()
	reader, writer := io.Pipe()
	s := &stream{t: t, lines: make(chan line, 100), changed: make(chan ContainerEvent)}
	options := DefaultOptions()
	options.Tick = 5 * time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Stream{source, s.changed, writer, options}.Run(ctx)
		_ = writer.Close()
	}()
	go func() {
		scanner := bufio.NewScanner(reader)
		for scanner.Scan() {
			var next line
			if json.Unmarshal(scanner.Bytes(), &next) == nil {
				s.lines <- next
			}
		}
	}()
	t.Cleanup(func() {
		cancel()
		require.NoError(t, <-done)
	})
	return s
}

func (s *stream) next(kind string) line {
	s.t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case got := <-s.lines:
			if got.Kind == kind {
				assert.InDelta(s.t, SchemaVersion, got.Version, 0)
				return got
			}
		case <-deadline:
			require.FailNow(s.t, "no line of kind "+kind)
		}
	}
}

func (s *stream) state() any {
	s.t.Helper()
	workspace, ok := s.next(KindWorkspace).Workspace.(map[string]any)
	require.True(s.t, ok)
	return workspace["state"]
}

func running(source *fakeSource) {
	source.workspaces = []Workspace{{
		ID: "a", Context: "team", Stamp: "1", Containers: testRuntimeKey, RunnerID: "a",
	}}
	source.states = map[string]string{"a": string(client.StatusRunning)}
}

func TestSnapshotThenChanges(t *testing.T) {
	source := &fakeSource{}
	running(source)
	s := start(t, source)

	assert.Equal(t, "Running", s.state())
	s.next(KindSynced)

	source.set(func() { source.states["a"] = string(client.StatusStopped) })
	s.changed <- ContainerEvent{Runtime: testRuntimeKey, RunnerID: "a"}
	assert.Equal(t, string(client.StatusStopped), s.state())

	source.set(func() {
		source.states["a"] = "Running"
		source.workspaces[0].Stamp = "2"
	})
	assert.Equal(t, "Running", s.state())

	source.set(func() { source.workspaces = nil })
	removed := s.next(KindWorkspaceRemoved)
	assert.Equal(t, "a", removed.ID)
	assert.Equal(t, "team", removed.Context)
}

func TestChangingRuntimeRechecksAnOtherwiseUnchangedWorkspace(t *testing.T) {
	source := &fakeSource{}
	running(source)
	s := start(t, source)
	assert.Equal(t, "Running", s.state())

	source.set(func() {
		source.states["a"] = string(client.StatusStopped)
		source.workspaces[0].Containers = "docker-new"
	})
	assert.Equal(t, string(client.StatusStopped), s.state())
}

func TestOperationInProgressShowsBeforeTheStatusCheck(t *testing.T) {
	source := &fakeSource{}
	running(source)
	s := start(t, source)
	s.next(KindSynced)

	source.set(func() {
		source.workspaces[0].Stamp = "2"
		source.workspaces[0].LastOperation = &client.OperationSummary{State: "started"}
	})
	workspace, ok := s.next(KindWorkspace).Workspace.(map[string]any)
	require.True(t, ok)
	assert.Contains(t, workspace, "lastOperation")
}

func TestFailedCheckKeepsTheReason(t *testing.T) {
	source := &fakeSource{}
	running(source)
	source.failure = errors.New("no docker")
	source.states = nil
	s := start(t, source)

	workspace, ok := s.next(KindWorkspace).Workspace.(map[string]any)
	require.True(t, ok)
	assert.Equal(t, "no docker", workspace["statusError"])
	assert.NotContains(t, workspace, "state")
	s.next(KindSynced)
}

func TestAgentTasksAreSentWhenTheyDiffer(t *testing.T) {
	source := &fakeSource{tasks: Tasks{Items: []any{map[string]string{"name": "fix"}}}}
	running(source)
	s := start(t, source)

	tasks := s.next(KindAgentTasks)
	assert.Len(t, tasks.Tasks, 1)
	assert.Equal(t, "team", tasks.Context)
	source.set(func() { source.tasks = Tasks{} })
	s.changed <- ContainerEvent{Runtime: testRuntimeKey, RunnerID: "a"}
	assert.Empty(t, s.next(KindAgentTasks).Tasks)
}

func TestOnlyContainerStateEventsCount(t *testing.T) {
	for _, line := range []string{
		`{"Action":"die","Actor":{"Attributes":{"dev.containers.id":"app"}}}`,
		`{"Status":"start","Details":{"Attributes":{"dev.containers.id":"app"}}}`,
	} {
		event, ok := parseContainerEvent([]byte(line), "local")
		assert.True(t, ok)
		assert.Equal(t, "app", event.RunnerID)
	}
	for _, line := range []string{`{"Action":"exec_die"}`, "not json"} {
		_, ok := parseContainerEvent([]byte(line), "docker")
		assert.False(t, ok)
	}
}

type blockingSource struct {
	fakeSource
	started chan struct{}
	release chan struct{}
	exited  chan struct{}
}

func (b *blockingSource) State(ctx context.Context, _ Workspace) (string, error) {
	select {
	case b.started <- struct{}{}:
	case <-ctx.Done():
	}
	if b.exited != nil {
		<-ctx.Done()
		<-b.release
		close(b.exited)
		return "", ctx.Err()
	}
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case <-b.release:
		return string(client.StatusStopped), nil
	}
}

func TestStreamJoinsCanceledStatusLookup(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	source := &blockingSource{
		started: make(chan struct{}), release: make(chan struct{}), exited: make(chan struct{}),
	}
	running(&source.fakeSource)
	done := make(chan error, 1)
	go func() {
		done <- Stream{Source: source, Out: io.Discard, Options: DefaultOptions()}.Run(ctx)
	}()
	<-source.started
	cancel()
	select {
	case err := <-done:
		close(source.release)
		require.NoError(t, err)
		t.Fatal("stream returned before its canceled lookup exited")
	case <-time.After(50 * time.Millisecond):
	}
	close(source.release)
	select {
	case err := <-done:
		require.NoError(t, err)
		select {
		case <-source.exited:
		default:
			t.Error("lookup has not exited")
		}
	case <-time.After(time.Second):
		t.Error("stream did not shut down")
	}
}

func TestContainerEventsDoNotInvalidateTheInitialLookup(t *testing.T) {
	for _, runner := range []string{"unrelated", "a"} {
		t.Run(runner, func(t *testing.T) {
			source := &blockingSource{started: make(chan struct{}, 1), release: make(chan struct{})}
			running(&source.fakeSource)
			s := start(t, source)
			<-source.started
			for range 10 {
				s.changed <- ContainerEvent{Runtime: testRuntimeKey, RunnerID: runner}
			}
			close(source.release)
			assert.Equal(t, string(client.StatusStopped), s.state())
			s.next(KindSynced)
			if runner == "a" {
				select {
				case <-source.started:
				case <-time.After(time.Second):
					t.Fatal("no follow-up lookup")
				}
			}
			select {
			case <-source.started:
				t.Fatal("unexpected status lookup")
			case <-time.After(50 * time.Millisecond):
			}
		})
	}
}

func TestListenerReadsStateEventsAfterAnOversizedRecord(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh")
	}
	dir := t.TempDir()
	input := filepath.Join(dir, "events")
	require.NoError(t, os.WriteFile(input, []byte(strings.Repeat("a", 128<<10)+
		"\n"+`{"Action":"start","Actor":{"Attributes":{"dev.containers.id":"app"}}}`+"\n"), 0o600))
	script := filepath.Join(dir, "runtime")
	writeRuntimeScript(t, script, "#!/bin/sh\ncat \"$EVENT_FIXTURE\"\nexec sleep 10\n")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	listener := NewListener()
	docker := Runtime{Command: script, Env: []string{"EVENT_FIXTURE=" + input}}
	defer listener.Close()
	listener.Sync(ctx, map[string]Runtime{docker.Key(): docker})
	select {
	case event := <-listener.Changed:
		assert.Equal(t, ContainerEvent{Runtime: docker.Key(), RunnerID: "app"}, event)
	case <-time.After(time.Second):
		t.Fatal("no container event after the oversized record")
	}
}

func writeRuntimeScript(t *testing.T, path, script string) {
	t.Helper()
	require.NoError(
		t,
		os.WriteFile(path, []byte(script), 0o700),
	) // #nosec G306 -- The test must execute the fixture.
}

func processesExited(ctx context.Context, ids []string) bool {
	for _, id := range ids {
		probe := exec.CommandContext(
			ctx,
			"ps",
			"-o",
			"stat=",
			"-p",
			id,
		) // #nosec G204 -- Inspect fixture PIDs.
		out, _ := probe.Output()
		if state := strings.TrimSpace(string(out)); state != "" && !strings.HasPrefix(state, "Z") {
			return false
		}
	}
	return true
}

func TestListenerReapsProcessesOnRetirementAndEndOfOutput(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires sh and ps")
	}
	for _, mode := range []string{"retire", "eof", "close"} {
		t.Run(mode, func(t *testing.T) {
			dir := t.TempDir()
			script := filepath.Join(dir, "runtime")
			pids := filepath.Join(dir, "pids")
			writeRuntimeScript(t, script, `#!/bin/sh
sleep 10 >&- &
printf '%s %s\n' "$$" "$!" > "$PIDS"
printf '{"Action":"start"}\n'
if [ "$MODE" = eof ]; then exec >&-; fi
wait
`)
			docker := Runtime{Command: script, Env: []string{"PIDS=" + pids, "MODE=" + mode}}
			listener := NewListener()
			defer listener.Close()
			listener.Sync(t.Context(), map[string]Runtime{docker.Key(): docker})
			select {
			case <-listener.Changed:
			case <-time.After(time.Second):
				t.Fatal("runtime did not start")
			}
			raw, err := os.ReadFile(pids) // #nosec G304 -- Read an owned test fixture.
			require.NoError(t, err)
			ids := strings.Fields(string(raw))
			require.Len(t, ids, 2)
			switch mode {
			case "retire":
				listener.Sync(t.Context(), nil)
			case "close":
				listener.Close()
			}
			require.Eventually(t, func() bool {
				return processesExited(t.Context(), ids)
			}, time.Second, 10*time.Millisecond)
		})
	}
}
