// Package providertest provides a fake and a contract suite for pool providers.
package providertest

import (
	"cmp"
	"context"
	"errors"
	"maps"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/google/uuid"
)

// Method identifies a provider operation in the call log and fault controls.
type Method string

const (
	MethodSpawn         Method = "Spawn"
	MethodStart         Method = "Start"
	MethodExec          Method = "Exec"
	MethodReclaim       Method = "Reclaim"
	MethodReleaseShared Method = "ReleaseShared"
	MethodList          Method = "List"
	MethodDelete        Method = "Delete"

	networkKind   = "network"
	workspaceKind = provider.RoleWorkspace
	sidecarKind   = provider.RoleSidecar
	egressEnabled = "true"
)

// Call records one invocation. Delete records the resource and its label values.
type Call struct {
	Method   Method
	Pool     string
	Session  string
	Resource provider.Resource
}

// Fake is a concurrency-safe, in-memory pool provider. Its zero value is ready to use.
type Fake struct {
	mu        sync.Mutex
	startMu   sync.Mutex
	policies  map[string]provider.PolicyVerdict
	resources map[resourceKey]provider.Resource
	calls     []Call
	next      map[Method]error
	always    map[Method]error
	partial   error
	hook      func(context.Context, Call)
	started   map[string]int
	starts    int
	execs     []execOutcome
	execInput [][]byte
}

type resourceKey struct{ kind, name string }

var (
	_ provider.Provider = (*Fake)(nil)

	errNameUnavailable = errors.New("resource name is unavailable")
)

// FailNext sets a one-shot error for method. A nil error clears it.
func (f *Fake) FailNext(method Method, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.next == nil {
		f.next = make(map[Method]error)
	}
	f.next[method] = err
}

// SetError sets a persistent error for method. A nil error clears it.
func (f *Fake) SetError(method Method, err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.always == nil {
		f.always = make(map[Method]error)
	}
	f.always[method] = err
}

// FailNextSpawnAfterWorkspace makes the next spawn that creates resources
// return err after creating only its workspace. A nil error clears it.
func (f *Fake) FailNextSpawnAfterWorkspace(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.partial = err
}

// SetHook sets a hook that runs after recording a call and before acting on it.
// The mutex is not held, so the hook can block or inspect the fake.
func (f *Fake) SetHook(hook func(context.Context, Call)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hook = hook
}

// Calls returns a copy of recorded calls in entry order.
func (f *Fake) Calls() []Call {
	f.mu.Lock()
	defer f.mu.Unlock()
	calls := slices.Clone(f.calls)
	for i := range calls {
		calls[i].Resource = copyResource(calls[i].Resource)
	}
	return calls
}

// Add seeds a resource, replacing any resource with the same kind and name.
// It assigns a UID if the caller does not supply one.
func (f *Fake) Add(r provider.Resource) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.addLocked(copyResource(r))
}

// Snapshot returns a copy of all resources sorted by kind and name.
func (f *Fake) Snapshot() []provider.Resource {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.collect(func(provider.Resource) bool { return true })
}

// Spawn implements provider.Provider.
func (f *Fake) Spawn(ctx context.Context, spec provider.Spec) error {
	call := Call{Method: MethodSpawn, Pool: spec.Pool, Session: spec.Session}
	return f.run(ctx, call, func() error {
		if !session.OwnsID(spec.Pool, spec.Session) {
			return provider.ErrInvalidSession
		}
		if err := provider.CheckImage(spec.Image); err != nil {
			return err
		}
		if spec.Egress != nil {
			if err := provider.CheckImage(spec.Egress.Image); err != nil {
				return err
			}
		}
		return f.spawnLocked(spec)
	})
}

// SetStartPolicy scripts the enforced Start verdict for id.
func (f *Fake) SetStartPolicy(id string, verdict provider.PolicyVerdict) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.policies == nil {
		f.policies = make(map[string]provider.PolicyVerdict)
	}
	verdict.Violations = slices.Clone(verdict.Violations)
	f.policies[id] = verdict
}

// Start implements provider.Provider.
func (f *Fake) Start(ctx context.Context, pool, id string, opts provider.StartOptions) error {
	f.startMu.Lock()
	defer f.startMu.Unlock()
	call := Call{Method: MethodStart, Pool: pool, Session: id}
	var workspace provider.Resource
	var verdict provider.PolicyVerdict
	err := f.run(ctx, call, func() error {
		var err error
		workspace, verdict, err = f.startPolicy(pool, id, opts)
		return err
	})
	if err != nil || workspace.UID == "" {
		return err
	}
	if verdict.Result != "" {
		if err := opts.Policy(ctx, verdict); err != nil {
			return err
		}
		if verdict.Result == provider.PolicyFailed {
			return provider.ErrPolicyFailed
		}
	}
	err = f.markStarted(ctx, call, workspace)
	if err == nil || verdict.Result == "" {
		return err
	}
	return errors.Join(err, recordUnstartedPolicy(ctx, opts.Policy))
}

func recordUnstartedPolicy(ctx context.Context, record provider.PolicyRecorder) error {
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
	defer cancel()
	return record(auditCtx, provider.PolicyVerdict{
		Result: provider.PolicyFailed, Violations: []string{"workspace_start"},
	})
}

// Started reports whether Start succeeded for the session and its workspace
// has not been removed or replaced since.
func (f *Fake) Started(pool, id string) bool {
	return f.State(pool, id).Running
}

// State reports a session's workspace as the contract harness sees it. The
// token changes only when Start takes a stopped workspace to running.
func (f *Fake) State(pool, id string) WorkspaceState {
	f.mu.Lock()
	defer f.mu.Unlock()
	r, ok := f.workspace(pool, id, false)
	began := f.started[r.UID]
	if !ok || began == 0 {
		return WorkspaceState{}
	}
	return WorkspaceState{Running: true, Began: strconv.Itoa(began)}
}

// Reclaim implements provider.Provider.
func (f *Fake) Reclaim(ctx context.Context, pool, id string) error {
	call := Call{Method: MethodReclaim, Pool: pool, Session: id}
	return f.run(ctx, call, func() error {
		if !session.OwnsID(pool, id) {
			return provider.ErrInvalidSession
		}
		for key, r := range f.resources {
			if belongsTo(r, pool, id) {
				delete(f.resources, key)
				delete(f.started, r.UID)
			}
		}
		return nil
	})
}

// ReleaseShared implements provider.Provider.
func (f *Fake) ReleaseShared(ctx context.Context, pool string) error {
	return f.run(ctx, Call{Method: MethodReleaseShared, Pool: pool}, func() error { return nil })
}

// List implements provider.Provider.
func (f *Fake) List(ctx context.Context, pool string) ([]provider.Resource, error) {
	var resources []provider.Resource
	err := f.run(ctx, Call{Method: MethodList, Pool: pool}, func() error {
		resources = f.collect(func(r provider.Resource) bool { return inPool(r, pool) })
		return nil
	})
	return resources, err
}

// Delete implements provider.Provider.
func (f *Fake) Delete(ctx context.Context, pool string, resource provider.Resource) error {
	call := Call{
		Method:   MethodDelete,
		Pool:     pool,
		Session:  resource.Labels[provider.LabelSession],
		Resource: resource,
	}
	return f.run(ctx, call, func() error {
		if resource.UID == "" {
			return provider.ErrUIDRequired
		}
		key := keyFor(resource)
		if live, ok := f.resources[key]; ok && live.UID == resource.UID &&
			inPool(live, pool) && sameSession(live, resource) {
			delete(f.resources, key)
			delete(f.started, live.UID)
		}
		return nil
	})
}

func (f *Fake) startPolicy(
	pool, id string,
	opts provider.StartOptions,
) (provider.Resource, provider.PolicyVerdict, error) {
	var verdict provider.PolicyVerdict
	if !session.OwnsID(pool, id) {
		return provider.Resource{}, verdict, provider.ErrInvalidSession
	}
	workspace, ok := f.workspace(pool, id, false)
	if !ok {
		return provider.Resource{}, verdict, provider.ErrNotFound
	}
	if workspace.Labels[provider.LabelEgress] != egressEnabled {
		return workspace, verdict, nil
	}
	if !f.hasEnforcer(pool, id) {
		return provider.Resource{}, verdict, provider.ErrEnforcerUnavailable
	}
	if opts.Policy == nil {
		return provider.Resource{}, verdict, provider.ErrPolicyRecorderRequired
	}
	if f.started[workspace.UID] != 0 {
		return provider.Resource{}, verdict, nil
	}
	verdict = f.policies[id]
	verdict.Result = cmp.Or(verdict.Result, provider.PolicyOK)
	verdict.Violations = slices.Clone(verdict.Violations)
	return workspace, verdict, nil
}

func (f *Fake) markStarted(ctx context.Context, call Call, workspace provider.Resource) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	live, ok := f.workspace(call.Pool, call.Session, false)
	if !ok || live.UID != workspace.UID {
		return provider.ErrNotFound
	}
	if f.started == nil {
		f.started = make(map[string]int)
	}
	if f.started[workspace.UID] == 0 {
		f.starts++
		f.started[workspace.UID] = f.starts
	}
	return nil
}

func (f *Fake) workspace(pool, id string, requireRole bool) (provider.Resource, bool) {
	for _, r := range f.resources {
		role, labelled := r.Labels[provider.LabelRole]
		if r.Kind == workspaceKind &&
			(role == provider.RoleWorkspace || !requireRole && !labelled) &&
			belongsTo(r, pool, id) {
			return r, true
		}
	}
	return provider.Resource{}, false
}

func (f *Fake) hasEnforcer(pool, id string) bool {
	for _, r := range f.resources {
		if r.Kind == sidecarKind && r.Labels[provider.LabelEgress] == egressEnabled &&
			belongsTo(r, pool, id) {
			return true
		}
	}
	return false
}

func (f *Fake) run(ctx context.Context, call Call, act func() error) error {
	if !poolconfig.ValidPoolName(call.Pool) {
		return provider.ErrInvalidPool
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if hook := f.record(call); hook != nil {
		call.Resource = copyResource(call.Resource)
		hook(ctx, call)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := f.failure(call.Method); err != nil {
		return err
	}
	return act()
}

func (f *Fake) record(call Call) func(context.Context, Call) {
	f.mu.Lock()
	defer f.mu.Unlock()
	call.Resource = copyResource(call.Resource)
	f.calls = append(f.calls, call)
	return f.hook
}

func (f *Fake) failure(method Method) error {
	if err := f.next[method]; err != nil {
		delete(f.next, method)
		return err
	}
	return f.always[method]
}

func (f *Fake) spawnLocked(spec provider.Spec) error {
	for _, r := range f.resources {
		if belongsTo(r, spec.Pool, spec.Session) {
			return provider.ErrExists
		}
	}
	workspace := provider.Resource{
		Kind: workspaceKind,
		Name: spec.Session,
		Labels: map[string]string{
			provider.LabelPool:    spec.Pool,
			provider.LabelSession: spec.Session,
		},
	}
	network := copyResource(workspace)
	network.Kind = networkKind
	workspace.Labels[provider.LabelRole] = provider.RoleWorkspace
	if spec.Egress != nil {
		workspace.Labels[provider.LabelEgress] = egressEnabled
	}
	sidecar := copyResource(workspace)
	sidecar.Kind = sidecarKind
	sidecar.Labels[provider.LabelRole] = provider.RoleSidecar
	if f.spawnNamesTaken(spec, workspace, network, sidecar) {
		return errNameUnavailable
	}
	f.addLocked(workspace)
	if err := f.partial; err != nil {
		f.partial = nil
		return err
	}
	f.addLocked(network)
	if spec.Egress != nil {
		f.addLocked(sidecar)
	}
	return nil
}

func (f *Fake) spawnNamesTaken(
	spec provider.Spec,
	workspace, network, sidecar provider.Resource,
) bool {
	return f.nameTaken(workspace) || f.nameTaken(network) ||
		(spec.Egress != nil && f.nameTaken(sidecar))
}

func (f *Fake) nameTaken(r provider.Resource) bool {
	_, ok := f.resources[keyFor(r)]
	return ok
}

func (f *Fake) addLocked(r provider.Resource) {
	if role := r.Labels[provider.LabelRole]; r.Kind == workspaceKind &&
		(role == provider.RoleSidecar || role == provider.RoleProbe) {
		r.Kind = role
	}
	if f.resources == nil {
		f.resources = make(map[resourceKey]provider.Resource)
	}
	if r.UID == "" {
		r.UID = uuid.NewString()
	}
	key := keyFor(r)
	if previous, ok := f.resources[key]; ok && previous.UID != r.UID {
		delete(f.started, previous.UID)
	}
	f.resources[key] = r
}

func (f *Fake) collect(keep func(provider.Resource) bool) []provider.Resource {
	var resources []provider.Resource
	for _, r := range f.resources {
		if keep(r) {
			resources = append(resources, copyResource(r))
		}
	}
	slices.SortFunc(resources, func(a, b provider.Resource) int {
		return cmp.Or(cmp.Compare(a.Kind, b.Kind), cmp.Compare(a.Name, b.Name))
	})
	return resources
}

func inPool(r provider.Resource, pool string) bool {
	label, ok := r.Labels[provider.LabelPool]
	return ok && label == pool
}

func sameSession(a, b provider.Resource) bool {
	left, leftOK := a.Labels[provider.LabelSession]
	right, rightOK := b.Labels[provider.LabelSession]
	return leftOK == rightOK && left == right
}

func belongsTo(r provider.Resource, pool, id string) bool {
	label, ok := r.Labels[provider.LabelSession]
	return inPool(r, pool) && ok && label == id
}

func keyFor(r provider.Resource) resourceKey {
	return resourceKey{kind: r.Kind, name: r.Name}
}

func copyResource(r provider.Resource) provider.Resource {
	r.Labels = maps.Clone(r.Labels)
	return r
}
