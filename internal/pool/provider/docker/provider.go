package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

const (
	kindWorkspace = provider.RoleWorkspace
	kindSidecar   = provider.RoleSidecar
	kindProbe     = provider.RoleProbe
	kindNetwork   = "network"
	nounContainer = "container"
	idLength      = 64
	inspectBatch  = 100
	flagFormat    = "--format"
)

// kind is one Docker object type the provider manages. Containers go before
// networks so a network is empty when it is removed.
type kind struct {
	name   string
	noun   string
	list   []string
	remove []string
}

var kinds = []kind{
	{
		kindWorkspace, nounContainer,
		[]string{nounContainer, "ls", "--all", "--quiet", "--no-trunc"},
		[]string{nounContainer, "rm", "--force", "--volumes"},
	},
	{
		kindNetwork, kindNetwork,
		[]string{kindNetwork, "ls", "--quiet", "--no-trunc"},
		[]string{kindNetwork, "rm"},
	},
}

// Provider manages session resources through a Runner.
//
// Docker labels cannot change after an object is created and an object ID is
// never reused, so an inspect followed by a remove by full ID cannot act on a
// relabelled or replaced object. That is why Delete needs no other guard.
type Provider struct {
	egressIdentity func() (uid, gid int)
	waitReady      func(context.Context, string) error
	readyBound     time.Duration

	poolLocks  []PoolLock
	lockSource func(pool string) (PoolLock, error)

	docker Runner
	// locks orders Spawn and Reclaim of one session, so a rollback never
	// removes what a concurrent Spawn of that session just created.
	locks       sessionLocks
	bridgeLocks sessionLocks
	lockDir     string
	stateDir    string
	// settle is the pause between rollback sweeps, bound is how long a
	// rollback may take in all, createBound how long one create may run.
	settle      time.Duration
	bound       time.Duration
	createBound time.Duration
	pullBound   time.Duration
}

var _ provider.Provider = (*Provider)(nil)

// Option configures the Docker provider.
type Option func(*Provider)

// WithLockDir sets the private directory shared by providers on the same host.
// The default is a per-user devsy-pool-locks directory under os.TempDir. A
// custom directory must not sit under a parent that other users can write to
// without the sticky bit, because they could swap a parent after the check.
func WithLockDir(dir string) Option {
	return func(p *Provider) { p.lockDir = filepath.Clean(dir) }
}

// WithStateDir sets the private, host-side directory for persistent session
// files. Its parent must be trusted, like the parent of the lock directory.
func WithStateDir(dir string) Option {
	return func(p *Provider) { p.stateDir = filepath.Clean(dir) }
}

// WithEgressReadiness waits for the pool's event server to hear from a sidecar.
// The waiter must honor context cancellation.
func WithEgressReadiness(wait func(context.Context, string) error) Option {
	return func(p *Provider) { p.waitReady = wait }
}

// New returns a Provider that runs docker commands through r.
func New(r Runner, options ...Option) *Provider {
	p := &Provider{
		lockDir:     defaultLockDir(),
		stateDir:    defaultStateDir(),
		docker:      r,
		settle:      settleDelay,
		bound:       rollbackTimeout,
		createBound: createTimeout,
		pullBound:   pullTimeout,
		readyBound:  10 * time.Second,
	}
	p.egressIdentity = processEgressIdentity
	for _, option := range options {
		option(p)
	}
	return p
}

// scope narrows a search. Empty fields match anything.
type scope struct {
	pool    string
	session string
	id      string
	labels  map[string]string
}

func (s scope) filters() []string {
	var args []string
	add := func(filter string) { args = append(args, "--filter", filter) }
	if s.pool != "" {
		add("label=" + provider.LabelPool + "=" + s.pool)
	}
	if s.session != "" {
		add("label=" + provider.LabelSession + "=" + s.session)
	}
	if s.id != "" {
		add("id=" + s.id)
	}
	for _, name := range slices.Sorted(maps.Keys(s.labels)) {
		add("label=" + name + "=" + s.labels[name])
	}
	return args
}

func (s scope) matches(r provider.Resource) bool {
	for name, value := range s.labels {
		if r.Labels[name] != value {
			return false
		}
	}
	return (s.pool == "" || r.Labels[provider.LabelPool] == s.pool) &&
		(s.session == "" || r.Labels[provider.LabelSession] == s.session) &&
		(s.id == "" || r.UID == s.id)
}

// List returns inspected containers and networks whose pool label equals pool.
// It skips objects confirmed gone during inspection and returns other errors.
func (p *Provider) List(ctx context.Context, pool string) ([]provider.Resource, error) {
	if err := checkPool(ctx, pool); err != nil {
		return nil, err
	}
	return p.find(ctx, kinds, scope{pool: pool})
}

// Reclaim removes the pool's containers, then its networks, for one session.
// It removes an event socket only if it can acquire the directory lease.
// Call Reclaim before closing the session's channel: it removes the sidecar,
// and Close then reads what the sidecar had already sent. A channel left open
// keeps its socket until Close removes it.
func (p *Provider) Reclaim(ctx context.Context, pool, sessionID string) error {
	if err := p.checkPoolLocked(ctx, pool); err != nil {
		return err
	}
	if !session.OwnsID(pool, sessionID) {
		return provider.ErrInvalidSession
	}
	unlock, err := p.locks.lock(ctx, sessionID)
	if err != nil {
		return unverified(err)
	}
	defer unlock()
	// Take the session lock before the bridge lock, as Spawn and Start do.
	unlockBridge, err := p.lockBridge(ctx, pool)
	if err != nil {
		return unverified(err)
	}
	defer unlockBridge()
	s := scope{pool: pool, session: sessionID}
	if err := p.refuseOtherRoot(ctx, s); err != nil {
		return err
	}
	removed, err := p.reclaimKinds(ctx, s, kinds)
	if err != nil {
		return err
	}
	return p.reclaimSessionState(ctx, s, removed.enforced)
}

// Delete removes one listed object when its live pool and session labels match.
func (p *Provider) Delete(ctx context.Context, pool string, r provider.Resource) error {
	if err := p.checkPoolLocked(ctx, pool); err != nil {
		return err
	}
	if r.UID == "" {
		return provider.ErrUIDRequired
	}
	k, ok := kindFor(r.Kind)
	if !ok || !validID(r.UID) {
		return nil
	}
	if ok, err := p.deletable(ctx, pool, k, r); !ok || err != nil {
		return err
	}
	return p.remove(ctx, k, r.UID)
}

// deletable reports whether the listed object is still live, unchanged and
// owned by this provider's pool directory.
func (p *Provider) deletable(
	ctx context.Context, pool string, k kind, r provider.Resource,
) (bool, error) {
	found, err := p.findAll(ctx, []kind{k}, scope{id: r.UID})
	if err != nil || len(found) == 0 || !unchanged(found[0], pool, r) {
		return false, err
	}
	return true, p.refuseForeignObject(pool, found[0])
}

func (p *Provider) reclaimSessionState(ctx context.Context, s scope, enforced bool) error {
	cleanupErr := errors.Join(p.removeEgressConfig(s, enforced), p.removeEgressSocket(s, enforced))
	// A refused or busy shared network must not keep the session from being
	// reclaimed: Reconcile reports it through ReleaseShared.
	if err := p.releaseUnusedBridge(ctx, s.pool); err != nil {
		return errors.Join(cleanupErr, ctx.Err())
	}
	return cleanupErr
}

// unchanged reports whether the live object is still in pool and still has
// the session label it was listed with.
func unchanged(live provider.Resource, pool string, listed provider.Resource) bool {
	return live.Labels[provider.LabelPool] == pool && sameSession(live.Labels, listed.Labels)
}

type reclaimInventory struct {
	count    int
	enforced bool
}

func (p *Provider) reclaimKinds(ctx context.Context, s scope, ks []kind) (reclaimInventory, error) {
	var errs []error
	var removed reclaimInventory
	for _, k := range ks {
		found, err := p.find(ctx, []kind{k}, s)
		if err != nil {
			return removed, errors.Join(append(errs, err)...)
		}
		removed.count += len(found)
		for _, r := range found {
			removed.enforced = removed.enforced || isEnforced(r)
			errs = append(errs, p.remove(ctx, k, r.UID))
		}
	}
	return removed, errors.Join(errs...)
}

func checkPool(ctx context.Context, pool string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !poolconfig.ValidPoolName(pool) {
		return provider.ErrInvalidPool
	}
	return nil
}

func kindFor(name string) (kind, bool) {
	if name == kindSidecar || name == kindProbe {
		return kinds[0], true
	}
	i := slices.IndexFunc(kinds, func(k kind) bool { return k.name == name })
	if i < 0 {
		return kind{}, false
	}
	return kinds[i], true
}

func sameSession(live, listed map[string]string) bool {
	a, aok := live[provider.LabelSession]
	b, bok := listed[provider.LabelSession]
	return aok == bok && a == b
}

// remove deletes by full ID. A failure is not an error when the object is
// already gone.
func (p *Provider) remove(ctx context.Context, k kind, id string) error {
	_, err := p.docker.Run(ctx, append(slices.Clone(k.remove), "--", id)...)
	if err == nil {
		return nil
	}
	if left, findErr := p.find(ctx, []kind{k}, scope{id: id}); findErr == nil && len(left) == 0 {
		return nil
	}
	return err
}

// find returns the objects in scope. When the provider holds the pool's lock it
// leaves out objects that carry another pool directory's root, so no caller
// discovers, reclaims or restarts another directory's session.
func (p *Provider) find(ctx context.Context, ks []kind, s scope) ([]provider.Resource, error) {
	found, err := p.findAll(ctx, ks, s)
	if err != nil || s.pool == "" {
		return found, err
	}
	root, locked, err := p.visibleRoot(s.pool)
	if err != nil {
		return nil, err
	}
	if !locked {
		return found, nil
	}
	return slices.DeleteFunc(found, func(r provider.Resource) bool {
		return foreignRoot(r, root)
	}), nil
}

func (p *Provider) findAll(ctx context.Context, ks []kind, s scope) ([]provider.Resource, error) {
	var out []provider.Resource
	for _, k := range ks {
		ids, err := p.listIDs(ctx, k, s)
		if err != nil {
			return nil, err
		}
		found, err := p.inspect(ctx, k, ids)
		if err != nil {
			return nil, err
		}
		for _, r := range found {
			if s.matches(r) {
				out = append(out, r)
			}
		}
	}
	return out, nil
}

func (p *Provider) listIDs(ctx context.Context, k kind, s scope) ([]string, error) {
	return p.filteredIDs(ctx, k, s.filters())
}

func (p *Provider) filteredIDs(ctx context.Context, k kind, filters []string) ([]string, error) {
	raw, err := p.docker.Run(ctx, append(slices.Clone(k.list), filters...)...)
	if err != nil {
		return nil, err
	}
	ids := strings.Fields(string(raw))
	for _, id := range ids {
		if !validID(id) {
			return nil, fmt.Errorf("docker %s ls returned an unexpected ID", k.noun)
		}
	}
	return ids, nil
}

func (p *Provider) inspect(ctx context.Context, k kind, ids []string) ([]provider.Resource, error) {
	var out []provider.Resource
	for batch := range slices.Chunk(ids, inspectBatch) {
		found, err := p.inspectBatch(ctx, k, batch)
		if err != nil {
			return nil, err
		}
		out = append(out, found...)
	}
	return out, nil
}

func (p *Provider) inspectBatch(
	ctx context.Context,
	k kind,
	batch []string,
) ([]provider.Resource, error) {
	raw, err := p.runInventoryInspect(ctx, k, batch)
	if err == nil {
		return decodeInventory(k, raw, batch)
	}
	if len(batch) == 1 {
		if inspectMissing(k, batch[0], err) {
			return nil, nil
		}
		return nil, err
	}
	var found []provider.Resource
	for _, id := range batch {
		one := []string{id}
		raw, err := p.runInventoryInspect(ctx, k, one)
		if inspectMissing(k, id, err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		items, err := decodeInventory(k, raw, one)
		if err != nil {
			return nil, err
		}
		found = append(found, items...)
	}
	return found, nil
}

func (p *Provider) runInventoryInspect(ctx context.Context, k kind, ids []string) ([]byte, error) {
	args := append([]string{k.noun, "inspect", flagFormat, "{{json .}}", "--"}, ids...)
	return p.docker.Run(ctx, args...)
}

func inspectMissing(k kind, id string, err error) bool {
	failure, ok := errors.AsType[*CommandError](err)
	if !ok || failure.Command != k.noun+" inspect" {
		return false
	}
	msg := inspectDiagnostic(failure.Stderr)
	switch k.noun {
	case nounContainer:
		return msg == "No such container: "+id || msg == "No such object: "+id
	case kindNetwork:
		return msg == "No such network: "+id || msg == "network "+id+" not found"
	default:
		return false
	}
}

func inspectDiagnostic(stderr string) string {
	if msg, ok := strings.CutPrefix(stderr, "Error response from daemon: "); ok {
		return msg
	}
	return strings.TrimPrefix(stderr, "Error: ")
}

func decodeInventory(k kind, raw []byte, ids []string) ([]provider.Resource, error) {
	found, err := decode(k, raw)
	if err != nil {
		return nil, err
	}
	expected := make(map[string]int, len(ids))
	for _, id := range ids {
		expected[id]++
	}
	for _, r := range found {
		expected[r.UID]--
		if expected[r.UID] < 0 {
			return nil, fmt.Errorf("docker %s inspect returned an unexpected ID", k.noun)
		}
	}
	if len(found) != len(ids) {
		return nil, fmt.Errorf("docker %s inspect did not return every requested ID", k.noun)
	}
	return found, nil
}

// inspected is the part of docker inspect output the provider reads. A
// container keeps its labels under Config, a network at the top level.
type inspected struct {
	ID     string            `json:"Id"`
	Name   string            `json:"Name"`
	Labels map[string]string `json:"Labels"`
	Config inspectedConfig   `json:"Config"`
}

type inspectedConfig struct {
	Labels map[string]string `json:"Labels"`
}

func decode(k kind, raw []byte) ([]provider.Resource, error) {
	var out []provider.Resource
	for line := range strings.SplitSeq(string(raw), "\n") {
		if strings.TrimSpace(line) == "" {
			continue
		}
		var in inspected
		if err := json.Unmarshal([]byte(line), &in); err != nil {
			return nil, fmt.Errorf("docker %s inspect: %w", k.noun, err)
		}
		if !validID(in.ID) {
			return nil, fmt.Errorf("docker %s inspect returned an unexpected ID", k.noun)
		}
		name, labels := in.resourceKindAndLabels(k)
		if labels == nil {
			labels = map[string]string{}
		}
		out = append(out, provider.Resource{
			Kind:   name,
			Name:   strings.TrimPrefix(in.Name, "/"),
			UID:    in.ID,
			Labels: labels,
		})
	}
	return out, nil
}

func (in inspected) resourceKindAndLabels(k kind) (string, map[string]string) {
	if k.noun != nounContainer {
		return k.name, in.Labels
	}
	labels := in.Config.Labels
	switch role := labels[provider.LabelRole]; role {
	case kindProbe, kindSidecar:
		return role, labels
	}
	return kindWorkspace, labels
}

func validID(id string) bool {
	if len(id) != idLength {
		return false
	}
	for _, c := range id {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
