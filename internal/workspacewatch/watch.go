package workspacewatch

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"slices"
	"time"

	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/pkg/client"
)

const SchemaVersion = 1

const keyKind = "kind"

const (
	KindWorkspace        = "workspace"
	KindWorkspaceRemoved = "workspaceRemoved"
	KindAgentTasks       = "agentTasks"
	KindSynced           = "synced"
)

type Workspace struct {
	ID            string
	Context       string
	Provider      string
	LastOperation *client.OperationSummary
	Stamp         string
	Containers    string
}

type Status struct {
	ID            string                   `json:"id"`
	Context       string                   `json:"context"`
	Provider      string                   `json:"provider"`
	State         string                   `json:"state,omitempty"`
	StatusError   string                   `json:"statusError,omitempty"`
	LastOperation *client.OperationSummary `json:"lastOperation,omitempty"`
}

type Tasks struct {
	Items  []any
	Active bool
}

type Source interface {
	Workspaces(ctx context.Context) ([]Workspace, error)
	State(ctx context.Context, id string) (string, error)
	Tasks(ctx context.Context, id string) Tasks
	Stopped(id string) Tasks
	Interval(workspace Workspace) time.Duration
}

type Options struct {
	Tick      time.Duration
	Timeout   time.Duration
	TaskBusy  time.Duration
	TaskIdle  time.Duration
	Parallel  int
	MaxBackup time.Duration
}

func DefaultOptions() Options {
	return Options{
		Tick:      time.Second,
		Timeout:   20 * time.Second,
		TaskBusy:  10 * time.Second,
		TaskIdle:  time.Minute,
		Parallel:  4,
		MaxBackup: 5 * time.Minute,
	}
}

type entry struct {
	workspace  Workspace
	sent       *Status
	state      string
	checked    bool
	checking   bool
	stale      bool
	due        time.Time
	failures   int
	tasksSent  []byte
	tasksDue   time.Time
	tasksBusy  bool
	tasksStale bool
	generation int
}

type result struct {
	entry      *entry
	generation int
	apply      func(now time.Time) error
}

type watcher struct {
	source  Source
	options Options
	out     *json.Encoder
	entries map[string]*entry
	results chan result
	running int
	listed  bool
	synced  bool
}

type Stream struct {
	Source  Source
	Changed <-chan string
	Out     io.Writer
	Options Options
}

func (s Stream) Run(ctx context.Context) error {
	w := &watcher{
		source:  s.Source,
		options: s.Options,
		out:     json.NewEncoder(s.Out),
		entries: map[string]*entry{},
		results: make(chan result),
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ticker := time.NewTicker(s.Options.Tick)
	defer ticker.Stop()
	if err := w.scan(ctx); err != nil {
		return err
	}
	for {
		w.schedule(ctx, time.Now())
		if err := w.announceSynced(); err != nil {
			return err
		}
		if err := w.wait(ctx, ticker.C, s.Changed); err != nil || ctx.Err() != nil {
			return err
		}
	}
}

func (w *watcher) wait(ctx context.Context, tick <-chan time.Time, changed <-chan string) error {
	select {
	case <-tick:
		return w.scan(ctx)
	case containers := <-changed:
		w.recheck(containers)
	case done := <-w.results:
		return w.finish(done)
	case <-ctx.Done():
	}
	return nil
}

func (w *watcher) scan(ctx context.Context) error {
	workspaces, err := w.source.Workspaces(ctx)
	if err != nil {
		if w.listed {
			return nil
		}
		return err
	}
	w.listed = true
	seen := map[string]bool{}
	for _, workspace := range workspaces {
		seen[workspace.ID] = true
		known := w.entries[workspace.ID]
		if known == nil {
			w.entries[workspace.ID] = &entry{workspace: workspace}
			continue
		}
		if known.workspace.Stamp == workspace.Stamp {
			continue
		}
		known.workspace = workspace
		known.invalidate()
		if !inProgress(workspace.LastOperation) {
			continue
		}
		if err := w.publish(known); err != nil {
			return err
		}
	}
	return w.removeMissing(seen)
}

func inProgress(operation *client.OperationSummary) bool {
	return operation != nil && operation.State == string(status.StateStarted)
}

func (w *watcher) removeMissing(seen map[string]bool) error {
	for id := range w.entries {
		if seen[id] {
			continue
		}
		delete(w.entries, id)
		if err := w.write(map[string]any{keyKind: KindWorkspaceRemoved, "id": id}); err != nil {
			return err
		}
	}
	return nil
}

func (e *entry) invalidate() {
	e.generation++
	e.due, e.tasksDue = time.Time{}, time.Time{}
	e.failures = 0
	e.stale = e.checking
	e.tasksStale = e.tasksBusy
}

func (w *watcher) recheck(containers string) {
	for _, known := range w.entries {
		if known.workspace.Containers == containers {
			known.invalidate()
		}
	}
}

func (w *watcher) ids() []string {
	ids := make([]string, 0, len(w.entries))
	for id := range w.entries {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return ids
}

func (w *watcher) schedule(ctx context.Context, now time.Time) {
	ids := w.ids()
	for _, id := range ids {
		if known := w.entries[id]; w.free() && known.statusDue(now) {
			w.check(ctx, known)
		}
	}
	for _, id := range ids {
		if known := w.entries[id]; w.free() && known.taskCheckDue(now) {
			w.checkTasks(ctx, known)
		}
	}
}

func (w *watcher) free() bool {
	return w.running < w.options.Parallel
}

func (e *entry) statusDue(now time.Time) bool {
	return !e.checking && !now.Before(e.due)
}

func (e *entry) taskCheckDue(now time.Time) bool {
	return e.checked && !e.tasksBusy && !now.Before(e.tasksDue)
}

type job func(context.Context) func(time.Time) error

func (w *watcher) start(ctx context.Context, known *entry, work job) {
	w.running++
	generation := known.generation
	go func() {
		limited, cancel := context.WithTimeout(ctx, w.options.Timeout)
		defer cancel()
		done := result{entry: known, generation: generation, apply: work(limited)}
		select {
		case w.results <- done:
		case <-ctx.Done():
		}
	}()
}

func (w *watcher) finish(done result) error {
	w.running--
	return done.apply(time.Now())
}

func (w *watcher) current(known *entry) bool {
	return w.entries[known.workspace.ID] == known
}

func (w *watcher) check(ctx context.Context, known *entry) {
	known.checking, known.stale = true, false
	id := known.workspace.ID
	w.start(ctx, known, func(limited context.Context) func(time.Time) error {
		state, err := w.source.State(limited, id)
		return func(now time.Time) error {
			known.checking = false
			if !w.current(known) || known.stale {
				return nil
			}
			return w.record(known, state, err, now)
		}
	})
}

func (w *watcher) record(known *entry, state string, failure error, now time.Time) error {
	interval := w.source.Interval(known.workspace)
	message := ""
	if failure != nil {
		known.failures++
		interval = min(interval<<min(known.failures, 6), w.options.MaxBackup)
		message = failure.Error()
	} else {
		known.failures = 0
		if known.state != state {
			known.state = state
			known.tasksDue = time.Time{}
		}
	}
	known.checked = true
	known.due = now.Add(interval)
	return w.send(known, message)
}

func (w *watcher) publish(known *entry) error {
	if known.sent == nil {
		return nil
	}
	return w.send(known, known.sent.StatusError)
}

func (w *watcher) send(known *entry, message string) error {
	next := &Status{
		ID:            known.workspace.ID,
		Context:       known.workspace.Context,
		Provider:      known.workspace.Provider,
		State:         known.state,
		StatusError:   message,
		LastOperation: known.workspace.LastOperation,
	}
	if reflect.DeepEqual(known.sent, next) {
		return nil
	}
	known.sent = next
	return w.write(map[string]any{keyKind: KindWorkspace, "workspace": next})
}

func (w *watcher) checkTasks(ctx context.Context, known *entry) {
	known.tasksBusy, known.tasksStale = true, false
	id, running := known.workspace.ID, known.state == string(client.StatusRunning)
	w.start(ctx, known, func(limited context.Context) func(time.Time) error {
		var tasks Tasks
		if running {
			tasks = w.source.Tasks(limited, id)
		} else {
			tasks = w.source.Stopped(id)
		}
		return func(now time.Time) error {
			known.tasksBusy = false
			if !w.current(known) || known.tasksStale {
				return nil
			}
			return w.recordTasks(known, tasks, now)
		}
	})
}

func (w *watcher) recordTasks(known *entry, tasks Tasks, now time.Time) error {
	interval := w.options.TaskIdle
	if tasks.Active {
		interval = w.options.TaskBusy
	}
	known.tasksDue = now.Add(interval)
	items := tasks.Items
	if items == nil {
		items = []any{}
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return err
	}
	if string(encoded) == string(known.tasksSent) {
		return nil
	}
	known.tasksSent = encoded
	return w.write(map[string]any{
		keyKind:     KindAgentTasks,
		"workspace": known.workspace.ID,
		"tasks":     json.RawMessage(encoded),
	})
}

func (w *watcher) announceSynced() error {
	if w.synced {
		return nil
	}
	for _, known := range w.entries {
		if !known.checked {
			return nil
		}
	}
	w.synced = true
	return w.write(map[string]any{keyKind: KindSynced})
}

func (w *watcher) write(event map[string]any) error {
	event["schemaVersion"] = SchemaVersion
	return w.out.Encode(event)
}
