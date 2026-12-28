package workspacewatch

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/client"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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

func (f *fakeSource) State(_ context.Context, id string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.states[id], f.failure
}

func (f *fakeSource) Tasks(context.Context, string) Tasks {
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
	Workspace any     `json:"workspace"`
	Tasks     []any   `json:"tasks"`
	Version   float64 `json:"schemaVersion"`
}

type stream struct {
	t       *testing.T
	lines   chan line
	changed chan string
}

func start(t *testing.T, source Source) *stream {
	t.Helper()
	reader, writer := io.Pipe()
	s := &stream{t: t, lines: make(chan line, 100), changed: make(chan string)}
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
	source.workspaces = []Workspace{{ID: "a", Stamp: "1", Containers: "docker"}}
	source.states = map[string]string{"a": string(client.StatusRunning)}
}

func TestSnapshotThenChanges(t *testing.T) {
	source := &fakeSource{}
	running(source)
	s := start(t, source)

	assert.Equal(t, "Running", s.state())
	s.next(KindSynced)

	source.set(func() { source.states["a"] = "Stopped" })
	s.changed <- "docker"
	assert.Equal(t, "Stopped", s.state())

	source.set(func() {
		source.states["a"] = "Running"
		source.workspaces[0].Stamp = "2"
	})
	assert.Equal(t, "Running", s.state())

	source.set(func() { source.workspaces = nil })
	assert.Equal(t, "a", s.next(KindWorkspaceRemoved).ID)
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

	assert.Len(t, s.next(KindAgentTasks).Tasks, 1)
	source.set(func() { source.tasks = Tasks{} })
	s.changed <- "docker"
	assert.Empty(t, s.next(KindAgentTasks).Tasks)
}

func TestOnlyContainerStateEventsCount(t *testing.T) {
	assert.True(t, stateChanged(`{"Action":"die"}`))
	assert.True(t, stateChanged(`{"Status":"start"}`))
	assert.False(t, stateChanged(`{"Action":"exec_die"}`))
	assert.False(t, stateChanged("not json"))
}
