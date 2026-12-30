package workspacewatch

import (
	"context"
	"encoding/json"
	"io"
	"reflect"
	"slices"
	"strings"
	"sync"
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
	RunnerID      string
	Container     string
	Local         bool
}

type workspaceKey struct{ context, id string }

func (w Workspace) key() workspaceKey { return workspaceKey{w.Context, w.ID} }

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
	State(ctx context.Context, workspace Workspace) (string, error)
	Tasks(ctx context.Context, workspace Workspace) Tasks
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
	checkAgain bool
	tasksAgain bool
}

type result func(now time.Time) error

type watcher struct {
	source  Source
	options Options
	out     *json.Encoder
	entries map[workspaceKey]*entry
	results chan result
	workers sync.WaitGroup
	running int
	listed  bool
	synced  bool
}

type Stream struct {
	Source  Source
	Changed <-chan ContainerEvent
	Out     io.Writer
	Options Options
}

func (s Stream) Run(ctx context.Context) error {
	w := &watcher{
		source:  s.Source,
		options: s.Options,
		out:     json.NewEncoder(s.Out),
		entries: map[workspaceKey]*entry{},
		results: make(chan result),
	}
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		w.workers.Wait()
	}()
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

func (w *watcher) wait(
	ctx context.Context,
	tick <-chan time.Time,
	changed <-chan ContainerEvent,
) error {
	select {
	case <-tick:
		return w.scan(ctx)
	case event := <-changed:
		w.recheck(event)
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
	seen := make(map[workspaceKey]bool, len(workspaces))
	for _, workspace := range workspaces {
		key := workspace.key()
		seen[key] = true
		if err := w.update(key, workspace); err != nil {
			return err
		}
	}
	return w.removeMissing(seen)
}

func (w *watcher) update(key workspaceKey, workspace Workspace) error {
	known := w.entries[key]
	if known == nil {
		w.entries[key] = &entry{workspace: workspace}
		return nil
	}
	previous := known.workspace
	known.workspace = workspace
	if previous.Stamp != workspace.Stamp || previous.Containers != workspace.Containers ||
		previous.Local != workspace.Local {
		known.invalidate()
	}
	if !reflect.DeepEqual(previous.LastOperation, workspace.LastOperation) {
		known.refresh()
		if inProgress(workspace.LastOperation) {
			return w.publish(known)
		}
	}
	return nil
}

func inProgress(operation *client.OperationSummary) bool {
	return operation != nil && operation.State == string(status.StateStarted)
}

func (w *watcher) removeMissing(seen map[workspaceKey]bool) error {
	for key := range w.entries {
		if seen[key] {
			continue
		}
		delete(w.entries, key)
		if err := w.write(map[string]any{
			keyKind: KindWorkspaceRemoved, "id": key.id, "context": key.context,
		}); err != nil {
			return err
		}
	}
	return nil
}

func (e *entry) invalidate() {
	e.refresh()
	e.stale = e.checking
	e.tasksStale = e.tasksBusy
}

func (e *entry) refresh() {
	e.due, e.tasksDue = time.Time{}, time.Time{}
	e.failures = 0
	e.checkAgain, e.tasksAgain = e.checking, e.tasksBusy
}

func (w *watcher) recheck(event ContainerEvent) {
	for _, known := range w.entries {
		if event.matches(known.workspace) {
			known.refresh()
		}
	}
}

func (e ContainerEvent) matches(workspace Workspace) bool {
	if workspace.Containers != e.Runtime {
		return false
	}
	if workspace.Container != "" {
		return workspace.Container == e.Name ||
			(e.ID != "" && strings.HasPrefix(e.ID, workspace.Container))
	}
	return e.RunnerID != "" && workspace.RunnerID == e.RunnerID
}

func (w *watcher) keys() []workspaceKey {
	keys := make([]workspaceKey, 0, len(w.entries))
	for key := range w.entries {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, func(a, b workspaceKey) int {
		if order := strings.Compare(a.context, b.context); order != 0 {
			return order
		}
		return strings.Compare(a.id, b.id)
	})
	return keys
}

func (w *watcher) schedule(ctx context.Context, now time.Time) {
	keys := w.keys()
	for _, key := range keys {
		if known := w.entries[key]; w.free() && known.statusDue(now) {
			w.check(ctx, known)
		}
	}
	for _, key := range keys {
		if known := w.entries[key]; w.free() && known.taskCheckDue(now) {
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

func (w *watcher) start(ctx context.Context, work func(context.Context) result) {
	w.running++
	w.workers.Go(func() {
		limited, cancel := context.WithTimeout(ctx, w.options.Timeout)
		defer cancel()
		done := work(limited)
		select {
		case w.results <- done:
		case <-ctx.Done():
		}
	})
}

func (w *watcher) finish(done result) error {
	w.running--
	return done(time.Now())
}

func (w *watcher) current(known *entry) bool {
	return w.entries[known.workspace.key()] == known
}

func (w *watcher) check(ctx context.Context, known *entry) {
	known.checking, known.stale, known.checkAgain = true, false, false
	workspace := known.workspace
	w.start(ctx, func(limited context.Context) result {
		state, err := w.source.State(limited, workspace)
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
			known.tasksStale = known.tasksBusy
		}
	}
	known.checked = true
	if !known.checkAgain {
		known.due = now.Add(interval)
	}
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
	known.tasksBusy, known.tasksStale, known.tasksAgain = true, false, false
	workspace, running := known.workspace, known.state == string(client.StatusRunning)
	w.start(ctx, func(limited context.Context) result {
		var tasks Tasks
		if running {
			tasks = w.source.Tasks(limited, workspace)
		} else {
			tasks = w.source.Stopped(workspace.ID)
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
	if !known.tasksAgain {
		known.tasksDue = now.Add(interval)
	}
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
		"context":   known.workspace.Context,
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
