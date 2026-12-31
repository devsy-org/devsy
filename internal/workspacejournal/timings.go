package workspacejournal

import (
	"time"

	"github.com/devsy-org/devsy/internal/status"
)

type Step struct {
	Phase          status.Phase `json:"phase"`
	Step           string       `json:"step,omitempty"`
	Depth          int          `json:"depth"`
	State          status.State `json:"state"`
	DurationMillis int64        `json:"durationMillis"`
}

type Run struct {
	Pipeline       status.Pipeline `json:"pipeline"`
	Started        time.Time       `json:"started"`
	DurationMillis int64           `json:"durationMillis"`
	Steps          []Step          `json:"steps"`
}

type openStep struct {
	index       int
	started     time.Time
	operationID string
}

type runBuilder struct {
	run    Run
	open   map[string]openStep
	depths map[string]int
	top    map[string]bool
	ended  bool
}

func newRunBuilder(first Event) *runBuilder {
	return &runBuilder{
		run:    Run{Pipeline: first.Pipeline, Started: first.Timestamp},
		open:   map[string]openStep{},
		depths: map[string]int{},
		top:    map[string]bool{},
	}
}

func (b *runBuilder) startsNewRun(e Event) bool {
	if e.Pipeline != b.run.Pipeline || b.ended {
		return true
	}
	return e.State == status.StateStarted && e.ParentOperationID == "" &&
		(standaloneOperation(e) || b.top[stepName(e)])
}

func standaloneOperation(e Event) bool {
	if e.ParentOperationID != "" || e.Step != "" {
		return false
	}
	switch e.Phase {
	case status.PhaseStoppingWorkspace,
		status.PhaseDeletingWorkspace,
		status.PhaseImportingWorkspace:
		return true
	default:
		return false
	}
}

func stepName(e Event) string {
	return string(e.Phase) + "/" + e.Step
}

func stepKey(e Event) string {
	return e.OperationID + "/" + stepName(e)
}

func (b *runBuilder) add(e Event) {
	b.run.DurationMillis = e.Timestamp.Sub(b.run.Started).Milliseconds()
	if e.Phase == status.PhaseReady || e.Phase == status.PhaseFailed {
		b.ended = e.State != status.StateStarted
		return
	}
	if e.ParentOperationID == "" {
		b.top[stepName(e)] = true
	}
	key := stepKey(e)
	current, ok := b.open[key]
	if !ok {
		current = openStep{
			index:       len(b.run.Steps),
			started:     e.Timestamp,
			operationID: e.OperationID,
		}
		b.open[key] = current
		b.run.Steps = append(b.run.Steps, Step{
			Phase: e.Phase,
			Step:  e.Step,
			Depth: b.depth(e),
		})
	}
	step := &b.run.Steps[current.index]
	step.State = e.State
	step.DurationMillis = e.DurationMillis
	if step.DurationMillis == 0 {
		step.DurationMillis = e.Timestamp.Sub(current.started).Milliseconds()
	}
	if e.State != status.StateStarted {
		delete(b.open, key)
		b.ended = standaloneOperation(e)
	}
}

func (b *runBuilder) depth(e Event) int {
	depth := 0
	if parent, ok := b.depths[e.ParentOperationID]; ok {
		depth = parent + 1
	}
	if e.OperationID != "" {
		b.depths[e.OperationID] = depth
	}
	return depth
}

type supersededOperations map[string]bool

func (s supersededOperations) remember(b *runBuilder) {
	for _, step := range b.open {
		if step.operationID != "" {
			s[step.operationID] = true
		}
	}
}

func (s supersededOperations) includes(e Event) bool {
	if !s[e.ParentOperationID] {
		return s[e.OperationID]
	}
	if e.OperationID != "" {
		s[e.OperationID] = true
	}
	return true
}

func LastRun(events []Event) (Run, bool) {
	if len(events) == 0 {
		return Run{}, false
	}
	previous := supersededOperations{}
	builder := newRunBuilder(events[0])
	builder.add(events[0])
	for _, e := range events[1:] {
		if previous.includes(e) {
			continue
		}
		if builder.startsNewRun(e) {
			previous.remember(builder)
			builder = newRunBuilder(e)
		}
		builder.add(e)
	}
	return builder.run, true
}
