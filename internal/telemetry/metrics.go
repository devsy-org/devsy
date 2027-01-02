package telemetry

import (
	"cmp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/devsy-org/devsy/internal/status"
)

type ProviderKind string

const (
	ProviderKindMachine  ProviderKind = "machine"
	ProviderKindProxy    ProviderKind = "proxy"
	ProviderKindExternal ProviderKind = "external"
)

const (
	otherOperation = "other"
	maxOperations  = 4096
)

var activeMetrics atomic.Pointer[metrics]

type metrics struct {
	mu        sync.Mutex
	started   time.Time
	steps     map[stepKey]runningStep
	durations map[status.Phase]time.Duration
	failed    failedStep
	providers map[providerKey]*providerTotal
}

type stepKey struct {
	id    string
	phase status.Phase
}

type runningStep struct {
	started time.Time
	parent  string
}

type failedStep struct {
	phase     status.Phase
	ancestors []string
}

type providerKey struct {
	kind      ProviderKind
	operation string
}

type providerTotal struct {
	count    int
	duration time.Duration
}

func newMetrics() *metrics {
	return &metrics{
		started:   time.Now(),
		steps:     map[stepKey]runningStep{},
		durations: map[status.Phase]time.Duration{},
		providers: map[providerKey]*providerTotal{},
	}
}

func RecordProviderOperation(kind ProviderKind, operation string, duration time.Duration) {
	if m := activeMetrics.Load(); m != nil {
		m.providerOperation(kind, operation, duration)
	}
}

func knownOperation(operation string) string {
	switch operation {
	case "create",
		"start",
		"stop",
		"delete",
		"status",
		"describe",
		"command",
		"up",
		"ssh",
		"update",
		"Info",
		"Preflight",
		"ProvisioningPreflight",
		"ReusePreflight",
		"Confine",
		"Release",
		"Find",
		"TargetArchitecture",
		"RunImage",
		"Start",
		"Stop",
		"Delete",
		"Exec",
		"Logs":
		return operation
	default:
		return otherOperation
	}
}

func knownPhase(phase status.Phase) bool {
	return slices.Contains([]status.Phase{
		status.PhaseCloningRepository, status.PhaseResolvingConfig, status.PhaseInitializeCommand,
		status.PhasePreparingDevContainer, status.PhaseBuildingImage, status.PhaseStartingContainer,
		status.PhaseInjectingAgent, status.PhaseRunningLifecycleHook, status.PhaseWaitingFor,
		status.PhaseRunningCommand, status.PhaseConfiguringWorkspace, status.PhaseConfiguringSSH,
		status.PhaseStartingSSHTunnel, status.PhaseLaunchingIDE, status.PhaseStoppingWorkspace,
		status.PhaseDeletingWorkspace, status.PhaseRebuildingWorkspace,
		status.PhaseResettingWorkspace, status.PhaseImportingWorkspace,
		status.PhaseInstallingProvider, status.PhaseResolvingOptions, status.PhaseRunningInit,
	}, phase)
}

func (m *metrics) Report(event status.Event) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if event.Phase == status.PhaseFailed {
		m.failWithoutDetail(status.Phase(event.Step))
		return
	}
	if !knownPhase(event.Phase) {
		return
	}
	key := stepKey{id: event.OperationID, phase: event.Phase}
	if event.State == status.StateStarted {
		if len(m.steps) < maxOperations {
			m.steps[key] = runningStep{started: time.Now(), parent: event.ParentOperationID}
		}
		return
	}
	m.finishStep(key, event)
}

func (m *metrics) providerOperation(kind ProviderKind, operation string, duration time.Duration) {
	key := providerKey{kind: kind, operation: knownOperation(operation)}
	m.mu.Lock()
	defer m.mu.Unlock()
	total := m.providers[key]
	if total == nil {
		total = &providerTotal{}
		m.providers[key] = total
	}
	total.count++
	total.duration += duration
}

func (m *metrics) failWithoutDetail(phase status.Phase) {
	if m.failed.phase == "" && knownPhase(phase) {
		m.failed = failedStep{phase: phase}
	}
}

func (m *metrics) finishStep(key stepKey, event status.Event) {
	duration := event.Duration
	if step, ok := m.steps[key]; ok && duration <= 0 {
		duration = time.Since(step.started)
	}
	ancestors := m.ancestors(event.ParentOperationID)
	delete(m.steps, key)
	if event.State != status.StateFailed && event.State != status.StateSucceeded {
		return
	}
	m.durations[event.Phase] += duration
	m.trackFailure(key, event.State, ancestors)
}

func (m *metrics) trackFailure(key stepKey, state status.State, ancestors []string) {
	enclosesFailure := key.id != "" && slices.Contains(m.failed.ancestors, key.id)
	switch {
	case state == status.StateFailed && !enclosesFailure:
		m.failed = failedStep{phase: key.phase, ancestors: ancestors}
	case state == status.StateSucceeded && enclosesFailure:
		m.failed = failedStep{}
	}
}

func (m *metrics) ancestors(parent string) []string {
	var ids []string
	for parent != "" && len(ids) < maxOperations && !slices.Contains(ids, parent) {
		ids = append(ids, parent)
		next := ""
		for key, step := range m.steps {
			if key.id == parent {
				next = step.parent
				break
			}
		}
		parent = next
	}
	return ids
}

func (m *metrics) addTo(properties map[string]any, commandErr error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	properties["duration_ms"] = time.Since(m.started).Milliseconds()
	if len(m.durations) > 0 {
		steps := map[string]int64{}
		for phase, duration := range m.durations {
			steps[string(phase)] = duration.Milliseconds()
		}
		properties["step_durations_ms"] = steps
	}
	if commandErr != nil && m.failed.phase != "" {
		properties["failed_step"] = string(m.failed.phase)
	}
	if len(m.providers) > 0 {
		properties["provider_operations"] = m.providerOperations()
	}
}

func (m *metrics) providerOperations() []map[string]any {
	keys := make([]providerKey, 0, len(m.providers))
	for key := range m.providers {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b providerKey) int {
		return cmp.Or(cmp.Compare(a.kind, b.kind), cmp.Compare(a.operation, b.operation))
	})
	operations := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		total := m.providers[key]
		operations = append(operations, map[string]any{
			"kind":        string(key.kind),
			"operation":   key.operation,
			"count":       total.count,
			"duration_ms": total.duration.Milliseconds(),
		})
	}
	return operations
}
