package workspacejournal

import (
	"slices"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/status"
	"github.com/stretchr/testify/require"
)

func TestLastRun_TimesTheStepsOfTheLatestRun(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	at := func(ms int) time.Time { return start.Add(time.Duration(ms) * time.Millisecond) }
	up := func(ms int, id, parent string, phase status.Phase, state status.State) Event {
		return Event{
			Timestamp: at(ms), Pipeline: status.PipelineWorkspaceUp,
			OperationID: id, ParentOperationID: parent, Phase: phase, State: state,
		}
	}

	run, ok := LastRun([]Event{
		up(0, "op-1", "", status.PhasePreparingDevContainer, status.StateStarted),
		up(5, "op-1", "", status.PhasePreparingDevContainer, status.StateSucceeded),
		up(10000, "op-1", "", status.PhasePreparingDevContainer, status.StateStarted),
		up(10100, "op-2", "op-1", status.PhaseStartingContainer, status.StateStarted),
		up(12100, "op-2", "op-1", status.PhaseStartingContainer, status.StateSucceeded),
		up(13000, "op-1", "", status.PhasePreparingDevContainer, status.StateFailed),
		up(13000, "op-3", "", status.PhaseFailed, status.StateFailed),
	})
	if !ok {
		t.Fatal("no run")
	}

	if run.DurationMillis != 3000 || len(run.Steps) != 2 {
		t.Fatalf("run = %+v", run)
	}
	want := []Step{
		{Phase: status.PhasePreparingDevContainer, State: status.StateFailed, DurationMillis: 3000},
		{
			Phase:          status.PhaseStartingContainer,
			Depth:          1,
			State:          status.StateSucceeded,
			DurationMillis: 2000,
		},
	}
	if !slices.Equal(run.Steps, want) {
		t.Errorf("steps = %+v, want %+v", run.Steps, want)
	}
}

func TestLastRun_KeepsHostAndAgentStepsTogether(t *testing.T) {
	start := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	var events []Event
	add := func(id string, phase status.Phase, state status.State) {
		events = append(events, Event{
			Timestamp:   start.Add(time.Duration(len(events)) * time.Second),
			Pipeline:    status.PipelineWorkspaceUp,
			OperationID: id, Phase: phase, State: state,
		})
	}
	for range 2 {
		add("op-1", status.PhaseResolvingConfig, status.StateStarted)
		add("op-1", status.PhaseResolvingConfig, status.StateSucceeded)
		add("op-1", status.PhaseConfiguringWorkspace, status.StateStarted)
		add("op-1", status.PhaseConfiguringWorkspace, status.StateSucceeded)
		add("op-3", status.PhaseReady, status.StateStarted)
		add("op-3", status.PhaseReady, status.StateSucceeded)
	}

	run, ok := LastRun(events)
	if !ok || len(run.Steps) != 2 || run.DurationMillis != 5000 {
		t.Fatalf("run = %+v", run)
	}
}

func TestLastRunSeparatesLifecycleCommands(t *testing.T) {
	const root = "root"
	event := func(sec int64, phase status.Phase, state status.State) Event {
		return Event{
			Timestamp: time.Unix(sec, 0),
			Pipeline:  status.PipelineWorkspaceUp,
			Phase:     phase,
			State:     state,
		}
	}
	for _, phase := range []status.Phase{
		status.PhaseStoppingWorkspace, status.PhaseDeletingWorkspace, status.PhaseImportingWorkspace,
	} {
		t.Run(string(phase), func(t *testing.T) {
			begin := event(10, phase, status.StateStarted)
			begin.OperationID = root
			child := event(11, status.PhaseStoppingWorkspace, status.StateSucceeded)
			child.ParentOperationID = root
			end := event(12, phase, status.StateFailed)
			end.OperationID = root
			events := []Event{
				event(1, status.PhaseResolvingConfig, status.StateStarted),
				begin,
				child,
				end,
			}
			previous, ok := LastRun(events)
			require.True(t, ok)
			require.Equal(t, int64(2000), previous.DurationMillis)
			require.Len(t, previous.Steps, 2)
			require.Equal(t, 1, previous.Steps[1].Depth)

			events = append(events,
				event(100, status.PhaseResolvingConfig, status.StateStarted),
				event(101, status.PhaseReady, status.StateSucceeded),
			)
			run, ok := LastRun(events)
			require.True(t, ok)
			require.Equal(t, time.Unix(100, 0), run.Started)
			require.Equal(t, int64(1000), run.DurationMillis)
			require.Len(t, run.Steps, 1)
		})
	}
}

func TestLastRunOverlappingImports(t *testing.T) {
	at := func(sec int64, id string, state status.State) Event {
		return Event{
			Timestamp: time.Unix(sec, 0), OperationID: id, Pipeline: status.PipelineWorkspaceUp,
			Phase: status.PhaseImportingWorkspace, State: state,
		}
	}
	first := at(1, "first", status.StateStarted)
	second := at(2, "second", status.StateStarted)
	completed := at(4, "second", status.StateSucceeded)
	for _, events := range [][]Event{
		{first, second, at(3, "first", status.StateFailed), completed},
		{first, second, completed, at(5, "first", status.StateFailed)},
	} {
		run, ok := LastRun(events)
		require.True(t, ok)
		require.Equal(t, second.Timestamp, run.Started)
		require.Equal(t, int64(2000), run.DurationMillis)
		require.Equal(t, []Step{
			{
				Phase:          status.PhaseImportingWorkspace,
				State:          status.StateSucceeded,
				DurationMillis: 2000,
			},
		}, run.Steps)
	}
}

func TestLastRunIgnoresSupersededStartupDuringStop(t *testing.T) {
	start := Event{
		OperationID: "up",
		Phase:       status.PhaseResolvingConfig,
		State:       status.StateStarted,
	}
	stop := Event{
		OperationID: "stop",
		Phase:       status.PhaseStoppingWorkspace,
		State:       status.StateStarted,
	}
	child := Event{OperationID: "child", ParentOperationID: "up", State: status.StateStarted}
	late := start
	late.State = status.StateFailed
	end := stop
	end.State = status.StateSucceeded
	events := []Event{start, stop, child, late, end, {
		OperationID: "leaf", ParentOperationID: "child", State: status.StateSucceeded,
	}}
	for i := range events {
		events[i].Timestamp = time.Unix(int64(i), 0)
		events[i].Pipeline = status.PipelineWorkspaceUp
	}
	run, ok := LastRun(events)
	require.True(t, ok)
	require.Equal(t, int64(3000), run.DurationMillis)
	require.Equal(t, []Step{{
		Phase: status.PhaseStoppingWorkspace, State: status.StateSucceeded, DurationMillis: 3000,
	}}, run.Steps)
}

func TestLastRun_NoEvents(t *testing.T) {
	if _, ok := LastRun(nil); ok {
		t.Fatal("run found in an empty journal")
	}
}
