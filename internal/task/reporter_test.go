package task

import (
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/status"
)

const (
	reporterSecret = "reporter-secret-5521"
	stepName       = "compile"
	childOp        = "op-child"
	parentOp       = "op-parent"
	previous       = "previous"
	regionKey      = "region"
	regionValue    = "eu-west"
	compileCode    = "compile_failed"
	buildingPhase  = string(status.PhaseBuildingImage)
)

// A nil want means the event must leave the persisted state unchanged.
type reporterCase struct {
	name  string
	start func(*State)
	event status.Event
	want  func(*State)
}

func reporterCases() []reporterCase {
	return slices.Concat(
		reporterGuardCases(),
		reporterProgressCases(),
		reporterFailureCases(),
		reporterPartialFailureCases(),
		reporterRecoverableCases(),
		reporterRedactionCases(),
	)
}

func withStatus(s Status) func(*State) {
	return func(state *State) {
		state.Status = s
		state.Phase = "old-phase"
		state.Error = "earlier error"
	}
}

func withEarlierError(s Status) func(*State) {
	return func(state *State) {
		withStatus(s)(state)
		state.ErrorCode, state.ErrorHint = "earlier-code", "earlier-hint"
		state.ErrorContext = map[string]string{"earlier": "context"}
	}
}

func reporterGuardCases() []reporterCase {
	failed := status.Event{
		Phase: status.PhaseBuildingImage,
		State: status.StateFailed,
		Error: &status.ErrorInfo{Message: "late failure"},
	}
	started := status.Event{
		Phase: status.PhaseStartingContainer,
		Step:  "late",
		State: status.StateStarted,
	}
	cancelRequested := func(state *State) {
		withStatus(StatusRunning)(state)
		state.CancelRequested = true
	}
	return []reporterCase{
		{
			name:  "succeeded task ignores a failed event",
			start: withStatus(StatusSucceeded),
			event: failed,
		},
		{
			name:  "failed task ignores a started event",
			start: withStatus(StatusFailed),
			event: started,
		},
		{name: "cancel request ignores a started event", start: cancelRequested, event: started},
		{name: "cancel request ignores a failed event", start: cancelRequested, event: failed},
	}
}

func reporterProgressCases() []reporterCase {
	started := status.Event{
		Phase:             status.PhaseBuildingImage,
		Step:              stepName,
		State:             status.StateStarted,
		OperationID:       childOp,
		ParentOperationID: parentOp,
	}
	identity := func(state *State) {
		state.Phase = buildingPhase
		state.Step = stepName
		state.OperationID = childOp
		state.ParentOperationID = parentOp
	}
	return []reporterCase{
		{
			name:  "started event moves pending to running",
			start: withStatus(StatusPending),
			event: started,
			want: func(state *State) {
				identity(state)
				state.Status = StatusRunning
			},
		},
		{
			name:  "succeeded event moves pending to running",
			start: withStatus(StatusPending),
			event: status.Event{Phase: status.PhaseReady, State: status.StateSucceeded},
			want: func(state *State) {
				state.Status = StatusRunning
				state.Phase = "ready"
			},
		},
		{
			name: "event on a running task replaces identity and keeps duration and error",
			start: func(state *State) {
				withStatus(StatusRunning)(state)
				state.Step, state.OperationID, state.ParentOperationID = previous, previous, previous
				state.DurationMs = 7
				state.ErrorCode, state.ErrorHint = "old-code", "old-hint"
				state.ErrorContext = map[string]string{previous: regionKey}
			},
			event: status.Event{Phase: status.PhaseReady, State: status.StateSucceeded},
			want: func(state *State) {
				state.Phase = "ready"
				state.Step, state.OperationID, state.ParentOperationID = "", "", ""
			},
		},
	}
}

func reporterFailureCases() []reporterCase {
	info := &status.ErrorInfo{
		Code:    compileCode,
		Message: "image build failed",
		Hint:    "Retry the build.",
		Context: map[string]string{regionKey: regionValue},
	}
	failed := status.Event{
		Phase:             status.PhaseBuildingImage,
		Step:              stepName,
		State:             status.StateFailed,
		OperationID:       childOp,
		ParentOperationID: parentOp,
		Duration:          1500 * time.Millisecond,
		Error:             info,
	}
	wantFailed := func(state *State) {
		state.Status = StatusFailed
		state.Phase, state.Step = buildingPhase, stepName
		state.OperationID, state.ParentOperationID = childOp, parentOp
		state.DurationMs = 1500
		state.Error, state.ErrorCode, state.ErrorHint = "image build failed", compileCode, "Retry the build."
		state.ErrorContext = map[string]string{regionKey: regionValue}
	}
	return []reporterCase{
		{
			name:  "failure on a pending task",
			start: withStatus(StatusPending),
			event: failed,
			want:  wantFailed,
		},
		{
			name:  "failure on a running task",
			start: withStatus(StatusRunning),
			event: failed,
			want:  wantFailed,
		},
	}
}

func reporterPartialFailureCases() []reporterCase {
	return []reporterCase{
		{
			name:  "failure without error info keeps the earlier error fields",
			start: withEarlierError(StatusRunning),
			event: status.Event{
				Phase:    status.PhaseBuildingImage,
				State:    status.StateFailed,
				Duration: 250 * time.Millisecond,
			},
			want: func(state *State) {
				state.Status = StatusFailed
				state.Phase = buildingPhase
				state.DurationMs = 250
			},
		},
		{
			name: "failure replaces earlier error fields and duration",
			start: func(state *State) {
				withStatus(StatusRunning)(state)
				state.DurationMs = 9
				state.ErrorCode, state.ErrorHint = "old-code", "old-hint"
				state.ErrorContext = map[string]string{previous: regionKey}
			},
			event: status.Event{
				Phase: status.PhaseBuildingImage,
				State: status.StateFailed,
				Error: &status.ErrorInfo{Message: "new error"},
			},
			want: func(state *State) {
				state.Status = StatusFailed
				state.Phase = buildingPhase
				state.DurationMs = 0
				state.Error = "new error"
				state.ErrorCode, state.ErrorHint, state.ErrorContext = "", "", nil
			},
		},
	}
}

func reporterRecoverableCases() []reporterCase {
	info := &status.ErrorInfo{
		Code:    "ssh_unavailable",
		Message: "ssh is unavailable",
		Hint:    "Use the fallback.",
		Context: map[string]string{"host": "workspace"},
	}
	recorded := func(phase string) func(*State) {
		return func(state *State) {
			state.Status = StatusRunning
			state.Phase = phase
			state.DurationMs = 400
			state.Error, state.ErrorCode, state.ErrorHint = "ssh is unavailable", "ssh_unavailable", "Use the fallback."
			state.ErrorContext = map[string]string{"host": "workspace"}
		}
	}
	cases := make([]reporterCase, 0, 3)
	for _, phase := range []status.Phase{status.PhaseStartingSSHTunnel, status.PhaseConfiguringSSH} {
		cases = append(cases, reporterCase{
			name: "recoverable failure in " + string(
				phase,
			) + " keeps running with the error recorded",
			start: withStatus(StatusPending),
			event: status.Event{
				Phase:    phase,
				State:    status.StateFailed,
				Duration: 400 * time.Millisecond,
				Error:    info,
			},
			want: recorded(string(phase)),
		})
	}
	return append(cases, reporterCase{
		name:  "recoverable failure without error info keeps the earlier error",
		start: withEarlierError(StatusRunning),
		event: status.Event{
			Phase:    status.PhaseConfiguringSSH,
			State:    status.StateFailed,
			Duration: 400 * time.Millisecond,
		},
		want: func(state *State) {
			state.Phase = "configuring_ssh"
			state.DurationMs = 400
		},
	})
}

func reporterRedactionCases() []reporterCase {
	secretError := &status.ErrorInfo{
		Code:    "code-" + reporterSecret,
		Message: "message " + reporterSecret,
		Hint:    "hint " + reporterSecret,
		Context: map[string]string{"key-" + reporterSecret: "value-" + reporterSecret},
	}
	wantMasked := func(state *State) {
		state.Error, state.ErrorCode, state.ErrorHint = "message ***", "code-***", "hint ***"
		state.ErrorContext = map[string]string{"key-***": "value-***"}
	}
	return []reporterCase{
		{
			name:  "started event redacts the identity fields",
			start: withStatus(StatusPending),
			event: status.Event{
				Phase:             status.Phase("phase-" + reporterSecret),
				Step:              "step-" + reporterSecret,
				State:             status.StateStarted,
				OperationID:       "op-" + reporterSecret,
				ParentOperationID: "parent-" + reporterSecret,
			},
			want: func(state *State) {
				state.Status = StatusRunning
				state.Phase, state.Step = "phase-***", "step-***"
				state.OperationID, state.ParentOperationID = "op-***", "parent-***"
			},
		},
		{
			name:  "failure redacts every error field",
			start: withStatus(StatusRunning),
			event: status.Event{
				Phase: status.PhaseBuildingImage,
				State: status.StateFailed,
				Error: secretError,
			},
			want: func(state *State) {
				wantMasked(state)
				state.Status = StatusFailed
				state.Phase = buildingPhase
			},
		},
		{
			name:  "recoverable failure redacts every error field",
			start: withStatus(StatusRunning),
			event: status.Event{
				Phase: status.PhaseStartingSSHTunnel,
				State: status.StateFailed,
				Error: secretError,
			},
			want: func(state *State) {
				wantMasked(state)
				state.Phase = "starting_ssh_tunnel"
			},
		},
	}
}

func TestReporterAppliesEvents(t *testing.T) {
	for _, tc := range reporterCases() {
		t.Run(tc.name, func(t *testing.T) { runReporterCase(t, tc) })
	}
}

func runReporterCase(t *testing.T, tc reporterCase) {
	t.Helper()
	isolateCredentialEnv(t)
	t.Setenv("DEVSY_TASK_SECRET", reporterSecret)
	store := newTestStore(t)
	tk, err := store.Create(CreateOptions{})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := store.update(tk.ID(), tc.start); err != nil {
		t.Fatalf("seed state: %v", err)
	}
	before := readReporterState(t, store, tk.ID())

	tk.Reporter().Report(tc.event)

	got := readReporterState(t, store, tk.ID())
	want := *before
	if tc.want != nil {
		tc.want(&want)
	}
	got.UpdatedAt = want.UpdatedAt
	if !reflect.DeepEqual(*got, want) {
		t.Fatalf("state after %+v\n got:  %+v\n want: %+v", tc.event, *got, want)
	}
}

// The reporter masks the value of every credential-like variable in the host
// environment, so one that collides with a fixture string would change the
// expected output.
func isolateCredentialEnv(t *testing.T) {
	t.Helper()
	markers := []string{
		"PASSWORD",
		"PASSWD",
		"TOKEN",
		"SECRET",
		"API_KEY",
		"APIKEY",
		"AUTH",
		"CREDENTIAL",
		"PRIVATE_KEY",
		"ACCESS_KEY",
	}
	for _, entry := range os.Environ() {
		key, _, _ := strings.Cut(entry, "=")
		for _, marker := range markers {
			if strings.Contains(strings.ToUpper(key), marker) {
				t.Setenv(key, "")
				break
			}
		}
	}
}

func readReporterState(t *testing.T, store *Store, id string) *State {
	t.Helper()
	state, err := store.Get(id)
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	return state
}
