package providertest

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/suite"
)

// Image is the image reference contract specs carry. A real provider must
// be able to create a workspace from it.
const Image = "busybox:1.37"

const testImage = Image

// defaultSeeded is how many extra objects the list-everything spec seeds.
const defaultSeeded = 1000

const (
	unlabelledName  = "p5a-test-unlabelled"
	otherPoolName   = "p5a-test-other-pool"
	sessionOnlyName = "p5a-test-session-only"
	contractPool    = "p5a-test-contract-a"
	siblingPool     = "p5a-test-contract-a-b"
	prefixPool      = "p5a-test-contract-ab"
	foreignPool     = "p5a-test-contract-b"
)

// Harness supplies a fresh, empty provider per test and direct backend seeding
// for arbitrary labels. Seed replaces an existing object of the same kind and
// name with a new object that has a fresh UID. OnNextCall runs fn once inside the next operation,
// after it starts and before it changes resources. Inventory returns every
// object in the backend, labelled or not, so the suite can check that objects
// outside a pool are never touched. MaxSeeded caps the objects the list spec
// seeds, for backends where an object is costly, and 0 keeps the default of
// 1000. Workspace reports the state of a session's workspace straight from
// the backend. ScriptExec optionally scripts the next command's uncapped
// outcome. PrepareEgress optionally configures a spec for enforced Spawn.
// New, Seed, OnNextCall, Inventory and Workspace are required.
type Harness struct {
	MaxSeeded     int
	New           func(t *testing.T) provider.Provider
	Seed          func(t *testing.T, p provider.Provider, r provider.Resource)
	OnNextCall    func(t *testing.T, p provider.Provider, fn func())
	Inventory     func(t *testing.T, p provider.Provider) []provider.Resource
	Workspace     func(t *testing.T, p provider.Provider, pool, session string) WorkspaceState
	ScriptExec    func(p provider.Provider, result provider.ExecResult, err error)
	PrepareEgress func(t *testing.T, p provider.Provider, spec *provider.Spec)
}

// WorkspaceState is what a backend says about one session's workspace. Began
// is an opaque token that changes each time the workspace goes from stopped
// to running, and stays the same while it runs. A workspace that exits at
// once, as a bare image does, reports Running false.
type WorkspaceState struct {
	Running bool
	Began   string
}

type contractSuite struct {
	suite.Suite
	harness Harness
	p       provider.Provider
}

// RunContract checks the pool provider interface using harness.
func RunContract(t *testing.T, harness Harness) {
	t.Helper()
	if harness.New == nil || harness.Seed == nil ||
		harness.OnNextCall == nil || harness.Inventory == nil || harness.Workspace == nil {
		t.Fatal("providertest: Harness needs New, Seed, OnNextCall, Inventory and Workspace")
	}
	suite.Run(t, &contractSuite{harness: harness})
}

func (s *contractSuite) SetupTest() {
	s.p = s.harness.New(s.T())
}

func (s *contractSuite) TestEnforcedStartCancellationCorrectsPolicy() {
	if s.harness.PrepareEgress == nil {
		s.T().Skip("harness does not configure enforced egress")
	}
	spec := s.spec(contractPool)
	s.harness.PrepareEgress(s.T(), s.p, &spec)
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	auditErr := errors.New("follow-up audit rejected")
	var recorded []provider.PolicyVerdict
	opts := provider.StartOptions{
		Policy: func(auditCtx context.Context, v provider.PolicyVerdict) error {
			recorded = append(recorded, v)
			if len(recorded) == 1 {
				cancel()
				return nil
			}
			s.NoError(auditCtx.Err())
			_, bounded := auditCtx.Deadline()
			s.True(bounded)
			return auditErr
		},
	}
	err := s.p.Start(ctx, spec.Pool, spec.Session, opts)
	s.ErrorIs(err, context.Canceled)
	s.ErrorIs(err, auditErr)
	s.Equal([]provider.PolicyVerdict{
		{Result: provider.PolicyOK},
		{Result: provider.PolicyFailed, Violations: []string{"workspace_start"}},
	}, recorded)
	s.False(s.harness.Workspace(s.T(), s.p, spec.Pool, spec.Session).Running)
}

func (s *contractSuite) TestSpawnAndList() {
	specs := []provider.Spec{s.spec(contractPool), s.spec(siblingPool), s.spec(prefixPool)}
	for _, spec := range specs {
		s.Require().NoError(s.p.Spawn(s.T().Context(), spec))
	}
	for _, spec := range specs {
		resources := s.list(spec.Pool)
		s.Require().NotEmpty(resources)
		for _, r := range resources {
			s.Equal(spec.Pool, r.Labels[provider.LabelPool])
			s.Equal(spec.Session, r.Labels[provider.LabelSession])
			s.NotEmpty(r.UID)
			if r.Kind == workspaceKind {
				s.Equal(provider.RoleWorkspace, r.Labels[provider.LabelRole])
			}
		}
	}
}

func (s *contractSuite) TestListReturnsEveryResourceInPool() {
	seedCount := cmp.Or(s.harness.MaxSeeded, defaultSeeded)
	specs := []provider.Spec{s.spec(contractPool), s.spec(siblingPool)}
	want := make(map[string][]provider.Resource)
	for _, spec := range specs {
		s.Require().NoError(s.p.Spawn(s.T().Context(), spec))
		want[spec.Pool] = s.withoutUIDs(s.spawned(spec.Pool))
		s.Require().NotEmpty(want[spec.Pool])
	}
	kinds := []string{networkKind, workspaceKind}
	for i := range seedCount {
		pool := specs[i%len(specs)].Pool
		r := provider.Resource{
			Kind: kinds[i/len(specs)%len(kinds)],
			Name: fmt.Sprintf("p5a-test-seed-%04d", i),
			Labels: map[string]string{
				provider.LabelPool:    pool,
				provider.LabelSession: "invalid",
			},
		}
		s.seed(r)
		want[pool] = append(want[pool], r)
	}
	s.seed(provider.Resource{Kind: networkKind, Name: "p5a-test-unlabelled"})
	for _, spec := range specs {
		s.ElementsMatch(want[spec.Pool], s.withoutUIDs(s.list(spec.Pool)))
	}
}

func (s *contractSuite) TestDuplicateSpawnChangesNothing() {
	spec := s.spec(contractPool)
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	before := s.list(spec.Pool)
	s.Require().NotEmpty(before)
	s.Require().ErrorIs(s.p.Spawn(ctx, spec), provider.ErrExists)
	s.ElementsMatch(before, s.list(spec.Pool))
}

func (s *contractSuite) TestReclaimIsScopedAndIdempotent() {
	ctx := s.T().Context()
	first, second := s.spec(contractPool), s.spec(contractPool)
	other := s.spec(siblingPool)
	s.Require().NoError(s.p.Spawn(ctx, second))
	keep := s.list(second.Pool)
	s.Require().NotEmpty(keep)
	s.Require().NoError(s.p.Spawn(ctx, other))
	s.seed(provider.Resource{
		Kind: networkKind,
		Name: "p5a-test-foreign-session",
		Labels: map[string]string{
			provider.LabelPool:    other.Pool,
			provider.LabelSession: first.Session,
		},
	})
	otherResources := s.list(other.Pool)
	s.Require().True(slices.ContainsFunc(otherResources, func(r provider.Resource) bool {
		return r.Name == "p5a-test-foreign-session" &&
			r.Labels[provider.LabelSession] == first.Session
	}))
	s.Require().NoError(s.p.Spawn(ctx, first))
	s.Require().NoError(s.p.Reclaim(ctx, first.Pool, first.Session))
	s.ElementsMatch(keep, s.list(first.Pool))
	s.ElementsMatch(otherResources, s.list(other.Pool))
	s.Require().NoError(s.p.Reclaim(ctx, first.Pool, first.Session))
	s.ElementsMatch(keep, s.list(first.Pool))
}

func (s *contractSuite) TestSpawnRejectsInvalidSessionIDs() {
	ctx := s.T().Context()
	for _, id := range s.invalidSessionIDs() {
		s.Run(id, func() {
			spec := provider.Spec{Pool: contractPool, Session: id, Image: testImage}
			s.ErrorIs(s.p.Spawn(ctx, spec), provider.ErrInvalidSession)
			for _, pool := range []string{spec.Pool, siblingPool, foreignPool} {
				s.Empty(s.list(pool))
			}
		})
	}
}

func (s *contractSuite) TestStartIsIdempotentAndCreatesNothing() {
	ctx := s.T().Context()
	spec, other := s.spec(contractPool), s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(s.p.Spawn(ctx, other))
	before := s.list(spec.Pool)
	s.Require().NotEmpty(before)
	untouched := s.workspace(other)
	s.False(s.workspace(spec).Running, "Spawn must leave the workspace stopped")
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{}))
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{}))
	s.ElementsMatch(before, s.list(spec.Pool))
	s.Equal(untouched, s.workspace(other), "Start must not touch another session")
}

func (s *contractSuite) TestStartLeavesARunningWorkspaceAlone() {
	ctx := s.T().Context()
	spec := s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{}))
	first := s.workspace(spec)
	if !first.Running {
		s.T().Skip("the backend's workspace exits at once, so a repeat start is not observable")
	}
	for range 2 {
		s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{}))
		s.Equal(first, s.workspace(spec), "a repeat Start must not restart a running workspace")
	}
}

func (s *contractSuite) TestStartStaysInItsOwnPoolAndSession() {
	ctx := s.T().Context()
	spec, stray := s.spec(contractPool), s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(ctx, spec))
	before := s.workspace(spec)
	for _, pool := range []string{foreignPool, siblingPool} {
		s.ErrorIs(
			s.p.Start(ctx, pool, spec.Session, provider.StartOptions{}),
			provider.ErrInvalidSession,
			pool,
		)
	}
	s.seed(
		provider.Resource{
			Kind: workspaceKind,
			Name: "p5a-test-wrong-pool",
			Labels: map[string]string{
				provider.LabelPool: foreignPool, provider.LabelSession: stray.Session,
			},
		},
	)
	s.ErrorIs(
		s.p.Start(ctx, contractPool, stray.Session, provider.StartOptions{}),
		provider.ErrNotFound,
	)
	s.seed(
		provider.Resource{
			Kind: workspaceKind,
			Name: "p5a-test-wrong-session",
			Labels: map[string]string{
				provider.LabelPool:    contractPool,
				provider.LabelSession: s.spec(contractPool).Session,
			},
		},
	)
	s.ErrorIs(
		s.p.Start(ctx, contractPool, stray.Session, provider.StartOptions{}),
		provider.ErrNotFound,
	)
	s.Equal(before, s.workspace(spec))
}

func (s *contractSuite) TestStartNeedsAWorkspace() {
	ctx := s.T().Context()
	spec := s.spec(contractPool)
	s.ErrorIs(
		s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{}),
		provider.ErrNotFound,
	)
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.ErrorIs(
		s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{}),
		provider.ErrNotFound,
	)
	s.Empty(s.list(spec.Pool))
}

func (s *contractSuite) TestSidecarCanBeListedDeletedAndReclaimedWithoutStarting() {
	ctx := s.T().Context()
	spec := s.spec(contractPool)
	sidecar := provider.Resource{
		Kind: sidecarKind, Name: "p5a-test-sidecar",
		Labels: map[string]string{
			provider.LabelPool: spec.Pool, provider.LabelSession: spec.Session,
			provider.LabelRole: provider.RoleSidecar,
		},
	}
	s.seed(sidecar)
	only := s.list(spec.Pool)
	s.Require().Len(only, 1)
	s.Equal([]provider.Resource{sidecar}, s.withoutUIDs(only))
	s.Require().
		ErrorIs(s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{}), provider.ErrNotFound)
	s.Require().NoError(s.p.Delete(ctx, spec.Pool, only[0]))
	s.Empty(s.list(spec.Pool))
	s.seed(sidecar)
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.Empty(s.list(spec.Pool))
}

func (s *contractSuite) TestReleaseSharedIsIdempotentAndLeavesSessionsAlone() {
	ctx := s.T().Context()
	spec := s.spec(contractPool)
	s.Require().NoError(s.p.ReleaseShared(ctx, spec.Pool))
	s.Require().NoError(s.p.ReleaseShared(ctx, spec.Pool))
	s.Require().NoError(s.p.Spawn(ctx, spec))
	before := s.list(spec.Pool)
	s.Require().NotEmpty(before)
	s.Require().NoError(s.p.ReleaseShared(ctx, spec.Pool))
	s.ElementsMatch(before, s.list(spec.Pool))
}

func (s *contractSuite) TestStartRejectsInvalidSessionIDs() {
	for _, id := range s.invalidSessionIDs() {
		s.Run(id, func() {
			const pool = contractPool
			s.seed(provider.Resource{
				Kind: networkKind,
				Name: "p5a-test-" + id,
				Labels: map[string]string{
					provider.LabelPool:    pool,
					provider.LabelSession: id,
				},
			})
			before := s.list(pool)
			s.ErrorIs(
				s.p.Start(s.T().Context(), pool, id, provider.StartOptions{}),
				provider.ErrInvalidSession,
			)
			s.ElementsMatch(before, s.list(pool))
		})
	}
}

func (s *contractSuite) TestSpawnRejectsInvalidImages() {
	ctx := s.T().Context()
	for _, image := range []string{"", "-x", "--privileged", "a b", "a\tb", "a\nb", "a\x00b"} {
		s.Run(fmt.Sprintf("%q", image), func() {
			spec := s.spec(contractPool)
			spec.Image = image
			s.ErrorIs(s.p.Spawn(ctx, spec), provider.ErrInvalidImage)
			s.Empty(s.list(contractPool))
		})
	}
}

func (s *contractSuite) TestReclaimRejectsInvalidSessionIDs() {
	for _, id := range s.invalidSessionIDs() {
		s.Run(id, func() {
			const pool = contractPool
			s.seed(provider.Resource{
				Kind: networkKind,
				Name: "p5a-test-" + id,
				Labels: map[string]string{
					provider.LabelPool:    pool,
					provider.LabelSession: id,
				},
			})
			before := s.list(pool)
			s.Require().NotEmpty(before)
			s.ErrorIs(s.p.Reclaim(s.T().Context(), pool, id), provider.ErrInvalidSession)
			s.ElementsMatch(before, s.list(pool))
		})
	}
}

func (s *contractSuite) TestDeleteRemovesOnlyOneAndIsIdempotent() {
	ctx := s.T().Context()
	spec, other := s.spec(contractPool), s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(s.p.Spawn(ctx, other))
	before := s.list(spec.Pool)
	s.Require().GreaterOrEqual(len(before), 2)
	s.Require().NoError(s.p.Delete(ctx, spec.Pool, before[0]))
	s.ElementsMatch(before[1:], s.list(spec.Pool))
	s.Require().NoError(s.p.Delete(ctx, spec.Pool, before[0]))
	s.ElementsMatch(before[1:], s.list(spec.Pool))
}

func (s *contractSuite) TestDeleteIgnoresForgedPoolLabels() {
	ctx := s.T().Context()
	victim, caller := s.spec(siblingPool), s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(ctx, victim))
	s.Require().NoError(s.p.Spawn(ctx, caller))
	s.seed(provider.Resource{
		Kind: networkKind,
		Name: "p5a-test-foreign-orphan",
		Labels: map[string]string{
			provider.LabelPool: victim.Pool,
		},
	})
	before := s.list(victim.Pool)
	s.Require().
		True(slices.ContainsFunc(before, func(r provider.Resource) bool { return r.Name == "p5a-test-foreign-orphan" }))
	for _, live := range before {
		forged := live
		forged.Labels = map[string]string{
			provider.LabelPool:    caller.Pool,
			provider.LabelSession: caller.Session,
		}
		s.Require().NoError(s.p.Delete(ctx, caller.Pool, forged))
	}
	s.ElementsMatch(before, s.list(victim.Pool))
}

func (s *contractSuite) TestDeleteIgnoresAChangedSessionLabel() {
	ctx := s.T().Context()
	spec := s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(ctx, spec))
	before := s.list(spec.Pool)
	s.Require().NotEmpty(before)
	for _, r := range before {
		stale := provider.Resource{
			Kind: r.Kind, Name: r.Name, UID: r.UID, Labels: maps.Clone(r.Labels),
		}
		stale.Labels[provider.LabelSession] = s.spec(contractPool).Session
		s.Require().NoError(s.p.Delete(ctx, spec.Pool, stale))
		delete(stale.Labels, provider.LabelSession)
		s.Require().NoError(s.p.Delete(ctx, spec.Pool, stale))
	}
	s.ElementsMatch(before, s.list(spec.Pool))
}

func (s *contractSuite) TestDeleteIgnoresStaleUID() {
	ctx := s.T().Context()
	spec := s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(ctx, spec))
	first := s.list(spec.Pool)
	s.Require().NotEmpty(first)
	for _, r := range first {
		s.seed(provider.Resource{Kind: r.Kind, Name: r.Name, Labels: maps.Clone(r.Labels)})
	}
	replacement := s.list(spec.Pool)
	s.Require().Len(replacement, len(first))
	liveUIDs := make(map[resourceKey]string, len(replacement))
	for _, r := range replacement {
		liveUIDs[keyFor(r)] = r.UID
	}
	for _, r := range first {
		s.Require().NotEmpty(r.UID)
		s.Require().NotEmpty(liveUIDs[keyFor(r)], "%s/%s was not replaced", r.Kind, r.Name)
		s.Require().NotEqual(r.UID, liveUIDs[keyFor(r)], "%s/%s", r.Kind, r.Name)
		s.Require().NoError(s.p.Delete(ctx, spec.Pool, r))
	}
	s.ElementsMatch(replacement, s.list(spec.Pool))
}

func (s *contractSuite) TestDeleteRequiresUID() {
	spec := s.spec(contractPool)
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	before := s.list(spec.Pool)
	s.Require().NotEmpty(before)
	r := before[0]
	r.UID = ""
	s.ErrorIs(s.p.Delete(ctx, spec.Pool, r), provider.ErrUIDRequired)
	s.ElementsMatch(before, s.list(spec.Pool))
}

func (s *contractSuite) TestUnlabelledAndForeignObjectsAreNeverTouched() {
	ctx := s.T().Context()
	spec := s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.seed(provider.Resource{Kind: networkKind, Name: unlabelledName})
	s.seed(provider.Resource{
		Kind: networkKind,
		Name: otherPoolName,
		Labels: map[string]string{
			provider.LabelPool:    siblingPool,
			provider.LabelSession: spec.Session,
		},
	})
	s.seed(provider.Resource{
		Kind:   networkKind,
		Name:   sessionOnlyName,
		Labels: map[string]string{provider.LabelSession: spec.Session},
	})
	untouched := s.untouchedInventory()
	s.Require().Len(untouched, 3)
	for _, r := range s.list(spec.Pool) {
		s.Require().NoError(s.p.Delete(ctx, spec.Pool, r))
	}
	for _, r := range untouched {
		s.Require().NoError(s.p.Delete(ctx, spec.Pool, r))
	}
	s.ElementsMatch(untouched, s.untouchedInventory())
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.ElementsMatch(untouched, s.untouchedInventory())
}

func (s *contractSuite) TestListReturnsLabelCopies() {
	spec := s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(s.T().Context(), spec))
	before, changed := s.list(spec.Pool), s.list(spec.Pool)
	s.Require().NotEmpty(changed)
	delete(changed[0].Labels, provider.LabelPool)
	delete(changed[0].Labels, provider.LabelSession)
	s.ElementsMatch(before, s.list(spec.Pool))
}

func (s *contractSuite) TestCanceledOperationsDoNotChangeResources() {
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()
	spec := s.spec(contractPool)
	s.Require().ErrorIs(s.p.Spawn(ctx, spec), context.Canceled)
	s.Empty(s.list(spec.Pool))
	s.Require().NoError(s.p.Spawn(s.T().Context(), spec))
	before := s.list(spec.Pool)
	s.Require().NotEmpty(before)
	s.Require().ErrorIs(s.p.Reclaim(ctx, spec.Pool, spec.Session), context.Canceled)
	s.Require().ErrorIs(s.p.ReleaseShared(ctx, spec.Pool), context.Canceled)
	s.Require().
		ErrorIs(s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{}), context.Canceled)
	_, err := s.p.List(ctx, spec.Pool)
	s.Require().ErrorIs(err, context.Canceled)
	s.Require().ErrorIs(s.p.Delete(ctx, spec.Pool, before[0]), context.Canceled)
	s.ElementsMatch(before, s.list(spec.Pool))
}

func (s *contractSuite) TestCancellationInsideOperationsLeavesResourcesUnchanged() {
	spec, pending := s.spec(contractPool), s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(s.T().Context(), spec))
	before := s.list(spec.Pool)
	s.Require().NotEmpty(before)
	for _, op := range []struct {
		name string
		run  func(context.Context) error
	}{
		{"Spawn", func(ctx context.Context) error { return s.p.Spawn(ctx, pending) }},
		{"Reclaim", func(ctx context.Context) error { return s.p.Reclaim(ctx, spec.Pool, spec.Session) }},
		{"ReleaseShared", func(ctx context.Context) error { return s.p.ReleaseShared(ctx, spec.Pool) }},
		{"Start", func(ctx context.Context) error {
			return s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{})
		}},
		{"Delete", func(ctx context.Context) error { return s.p.Delete(ctx, spec.Pool, before[0]) }},
		{"List", func(ctx context.Context) error {
			_, err := s.p.List(ctx, spec.Pool)
			return err
		}},
	} {
		s.Run(op.name, func() {
			ctx, cancel := context.WithCancel(s.T().Context())
			defer cancel()
			s.harness.OnNextCall(s.T(), s.p, cancel)
			s.ErrorIs(op.run(ctx), context.Canceled)
			s.ElementsMatch(before, s.list(spec.Pool))
		})
	}
}

func (s *contractSuite) TestRejectsInvalidPoolNames() {
	ctx := s.T().Context()
	spec := s.spec(contractPool)
	s.Require().NoError(s.p.Spawn(ctx, spec))
	before := s.list(spec.Pool)
	s.Require().NotEmpty(before)
	for i, pool := range []string{"", "A", "a_b", strings.Repeat(contractPool, 33)} {
		s.Run("pool="+pool, func() {
			s.seed(provider.Resource{
				Kind:   networkKind,
				Name:   fmt.Sprintf("p5a-test-invalid-pool-%d", i),
				Labels: map[string]string{provider.LabelPool: pool},
			})
			s.ErrorIs(
				s.p.Spawn(ctx, provider.Spec{Pool: pool, Session: spec.Session, Image: testImage}),
				provider.ErrInvalidPool,
				"Spawn",
			)
			s.ErrorIs(s.p.Reclaim(ctx, pool, spec.Session), provider.ErrInvalidPool, "Reclaim")
			s.ErrorIs(s.p.ReleaseShared(ctx, pool), provider.ErrInvalidPool, "ReleaseShared")
			s.ErrorIs(
				s.p.Start(ctx, pool, spec.Session, provider.StartOptions{}),
				provider.ErrInvalidPool,
				"Start",
			)
			resources, err := s.p.List(ctx, pool)
			s.ErrorIs(err, provider.ErrInvalidPool, "List")
			s.Empty(resources)
			s.ErrorIs(s.p.Delete(ctx, pool, before[0]), provider.ErrInvalidPool, "Delete")
			s.ElementsMatch(before, s.list(spec.Pool))
		})
	}
}

func (s *contractSuite) untouchedInventory() []provider.Resource {
	s.T().Helper()
	var out []provider.Resource
	for _, r := range s.harness.Inventory(s.T(), s.p) {
		if r.Name == unlabelledName || r.Name == otherPoolName || r.Name == sessionOnlyName {
			out = append(out, r)
		}
	}
	return out
}

func (s *contractSuite) workspace(spec provider.Spec) WorkspaceState {
	s.T().Helper()
	return s.harness.Workspace(s.T(), s.p, spec.Pool, spec.Session)
}

func (s *contractSuite) seed(r provider.Resource) {
	s.T().Helper()
	s.harness.Seed(s.T(), s.p, r)
}

// spawned returns the pool's objects from Inventory, so the expectation does
// not depend on List itself.
func (s *contractSuite) spawned(pool string) []provider.Resource {
	s.T().Helper()
	var out []provider.Resource
	for _, r := range s.harness.Inventory(s.T(), s.p) {
		if r.Labels[provider.LabelPool] == pool {
			out = append(out, r)
		}
	}
	return out
}

func (s *contractSuite) withoutUIDs(resources []provider.Resource) []provider.Resource {
	s.T().Helper()
	result := make([]provider.Resource, len(resources))
	for i, r := range resources {
		s.NotEmpty(r.UID, "%s/%s", r.Kind, r.Name)
		r.UID = ""
		result[i] = r
	}
	return result
}

func (s *contractSuite) invalidSessionIDs() []string {
	return []string{s.spec(siblingPool).Session, s.spec(foreignPool).Session, "invalid"}
}

func (s *contractSuite) list(pool string) []provider.Resource {
	s.T().Helper()
	resources, err := s.p.List(s.T().Context(), pool)
	s.Require().NoError(err)
	return resources
}

func (s *contractSuite) spec(pool string) provider.Spec {
	s.T().Helper()
	id, err := session.NewID(pool)
	s.Require().NoError(err)
	return provider.Spec{Pool: pool, Session: id, Image: testImage}
}
