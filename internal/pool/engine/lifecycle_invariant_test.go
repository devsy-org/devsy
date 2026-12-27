//go:build !windows

package engine

import (
	"context"
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
)

type expiryListOutage struct{ Store }

func (s expiryListOutage) List() ([]session.Session, error) { return nil, errBoom }

func (s *EngineSuite) TestAmbiguousQueueExitDuringListOutageDoesNotCreateTickets() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1, MaxQueued: 1})
	f := s.setupRun()
	s.sessionIn(session.StateBusy)
	store := &ttlWriteStore{Store: s.store, blocked: writeEndSynced}
	f.eng.store, f.eng.ttl = expiryListOutage{store}, time.Minute
	ctx := s.T().Context()
	for i := range 8 {
		adm, err := f.eng.RunWithResult(ctx, fmt.Sprintf("rejected-%d", i), unexpectedRunJob)
		s.Require().ErrorIs(err, errBoom)
		cur := s.load(adm.Session.ID)
		s.Require().Equal(session.StateReclaiming, cur.State)
		s.Require().False(cur.Started)
		_, err = f.eng.Sweep(ctx)
		s.Require().ErrorIs(err, errBoom)
		s.Empty(f.eng.expiries)
	}
}

func (s *EngineSuite) TestPartialSpawnRetainsTicketUntilConfirmedReclaim() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1, MaxQueued: 1})
	f := s.setupRun()
	f.eng.ttl = time.Minute
	f.provider.FailNextSpawnAfterWorkspace(errBoom)
	f.provider.FailNext(providertest.MethodReclaim, errBoom)
	adm, err := f.eng.RunWithResult(s.T().Context(), runKey, unexpectedRunJob)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Require().Contains(f.eng.expiries, adm.Session.ID)
	s.Require().NotEmpty(f.provider.Snapshot())

	s.now = time.Now().Add(sweepErrorDelay)
	_, err = f.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	s.Empty(f.eng.expiries)
	s.Empty(f.provider.Snapshot())
}

type deletedSyncOutage struct{ Store }

func (s deletedSyncOutage) Transition(
	id string, from, to session.State, reason string,
) (session.Session, error) {
	cur, err := s.Store.Transition(id, from, to, reason)
	if err == nil && to == session.StateDeleted {
		return session.Session{}, errBoom
	}
	return cur, err
}

func (s *EngineSuite) TestConfirmedRemovalFreesCapacityAfterDeletedStatePublishesWithError() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1, MaxQueued: 1})
	f := s.setupRun()
	f.eng.store = deletedSyncOutage{s.store}
	ctx := s.T().Context()
	first, err := f.eng.RunWithResult(ctx, runKey, completedRunJob)
	s.Require().ErrorIs(err, errBoom)
	s.Require().Equal(session.StateDeleted, s.load(first.Session.ID).State)
	s.Require().Contains(f.eng.expiries, first.Session.ID)

	f.eng.store = s.store
	s.Require().True(f.eng.expiries[first.Session.ID].removed)
	second, err := f.eng.RunWithResult(ctx, "unrelated-key", completedRunJob)
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, second.Session.State)
	s.Equal(2, s.reclaimCalls())
	s.Empty(f.eng.expiries)
}

func (s *EngineSuite) TestRunReusesSameKeyAfterConfirmedRemovalAndRowLoss() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 1, MaxQueued: 1})
	f := s.setupRun()
	store := &ttlWriteStore{Store: s.store, blocked: writeDeleted}
	f.eng.store = store
	ctx := s.T().Context()

	first, err := f.eng.RunWithResult(ctx, runKey, completedRunJob)
	s.Require().ErrorIs(err, errBoom)
	id := first.Session.ID
	s.Require().Equal(session.StateReclaiming, s.load(id).State)
	s.Require().True(f.eng.expiries[id].removed)
	s.Require().Equal(1, s.reclaimCalls())
	s.Require().Empty(f.provider.Snapshot())
	s.Require().NoError(os.Remove(filepath.Join(s.sessionsDir, id+".json")))
	store.blocked = ""

	ran := false
	retry, err := f.eng.RunWithResult(
		ctx,
		runKey,
		func(ctx context.Context, id string) (JobResult, error) {
			ran = true
			return completedRunJob(ctx, id)
		},
	)
	s.Require().NoError(err)
	s.True(ran)
	s.True(retry.Existing)
	s.Equal(id, retry.Session.ID)
	s.Equal(session.StateDeleted, retry.Session.State)
	s.Equal(2, s.reclaimCalls())
	s.Empty(f.provider.Snapshot())
}

func (s *EngineSuite) TestPreAdmissionTicketRetirementRequiresProofAndFreshAbsence() {
	const claimed = "claimed"
	e := s.eng
	keyHash := [32]byte{1}
	listed := s.sessionIn(session.StateQueued).ID
	for _, id := range []string{listed, "removed", "owned", claimed} {
		e.expiries[id] = sessionExpiry{removed: true, keyHash: keyHash}
	}
	e.expiries["unconfirmed"] = sessionExpiry{keyHash: keyHash}
	e.expiries["different"] = sessionExpiry{removed: true}
	e.runOwners["owned"] = true
	e.sweeping = &sweepAttempt{id: claimed}

	e.store = expiryListOutage{s.store}
	s.Require().ErrorIs(e.discardRemovedBeforeAdmit(keyHash), errBoom)
	s.Len(e.expiries, 6)

	e.store = s.store
	s.Require().NoError(e.discardRemovedBeforeAdmit(keyHash))
	s.NotContains(e.expiries, "removed")
	for _, id := range []string{listed, "owned", claimed, "unconfirmed", "different"} {
		s.Contains(e.expiries, id)
	}
	s.Zero(s.reclaimCalls())
}

type absentInventoryOutage struct {
	Store
	failed int
}

func (s *absentInventoryOutage) List() ([]session.Session, error) {
	rows, err := s.Store.List()
	if err == nil && len(rows) == 0 && s.failed == 0 {
		s.failed++
		return nil, errBoom
	}
	return rows, err
}

func (s *EngineSuite) removeConfirmedRunRow() (runFixture, string) {
	s.T().Helper()
	s.setupWithLimits(session.Limits{MaxConcurrent: 1, MaxQueued: 1})
	f := s.setupRun()
	f.eng.store = &ttlWriteStore{Store: s.store, blocked: writeDeleted}
	first, err := f.eng.RunWithResult(s.T().Context(), runKey, completedRunJob)
	s.Require().ErrorIs(err, errBoom)
	id := first.Session.ID
	s.Require().True(f.eng.expiries[id].removed)
	s.Require().Empty(f.provider.Snapshot())
	s.Require().NoError(os.Remove(filepath.Join(s.sessionsDir, id+".json")))
	return f, id
}

func (s *EngineSuite) TestSameKeyInventoryFailureLeavesNoReplayRow() {
	f, id := s.removeConfirmedRunRow()
	f.eng.store = &absentInventoryOutage{Store: s.store}
	ctx := s.T().Context()
	first, err := f.eng.RunWithResult(ctx, runKey, unexpectedRunJob)
	s.Require().ErrorIs(err, errBoom)
	s.Zero(first)
	rows, err := s.store.List()
	s.Require().NoError(err)
	s.Empty(rows)

	ran := false
	job := func(ctx context.Context, id string) (JobResult, error) {
		ran = true
		return completedRunJob(ctx, id)
	}
	retry, err := f.eng.RunWithResult(ctx, runKey, job)
	s.Require().NoError(err)
	s.True(ran)
	s.True(retry.Existing)
	s.Equal(id, retry.Session.ID)
	s.Empty(f.provider.Snapshot())
}

func (s *EngineSuite) TestOtherKeyDoesNotListBeforeAdmit() {
	f, id := s.removeConfirmedRunRow()
	outage := &absentInventoryOutage{Store: s.store}
	f.eng.store = outage
	next, err := f.eng.RunWithResult(s.T().Context(), "other-key", completedRunJob)
	s.Require().NoError(err)
	s.Zero(outage.failed)
	s.NotEqual(id, next.Session.ID)
	s.Equal(session.StateDeleted, next.Session.State)
}

func (s *EngineSuite) TestShutdownRetriesExpiryAfterSuccessfulList() {
	cur := s.expiredReadyWorkspace()
	store := &ttlWriteStore{Store: s.store, blocked: listSessions}
	s.eng.store = store
	s.Require().ErrorIs(s.eng.Shutdown(s.T().Context()), errBoom)
	s.Zero(s.reclaimCalls())
	s.NotEmpty(s.fake.Snapshot())

	store.blocked = readSession
	s.Require().ErrorIs(s.eng.Shutdown(s.T().Context()), errBoom)
	s.Zero(s.reclaimCalls())
	s.NotEmpty(s.fake.Snapshot())

	store.blocked = ""
	s.fake.FailNext(providertest.MethodReclaim, errBoom)
	s.Require().NoError(s.eng.Shutdown(s.T().Context()))
	s.Equal(2, s.reclaimCalls())
	s.Empty(s.fake.Snapshot())
	s.assertAuditedExpiryReclaims(cur.ID, resultPartial, resultDeleted)
}

type confirmationProvider struct {
	provider.Provider
	mode   int
	last   string
	proofs map[string]bool
}

const (
	confirmNormal = iota
	confirmReclaimError
	confirmListError
)

func (p *confirmationProvider) Reclaim(ctx context.Context, pool, id string) error {
	p.last = ""
	if err := p.Provider.Reclaim(ctx, pool, id); err != nil {
		return err
	}
	if p.mode == confirmReclaimError {
		return errBoom
	}
	p.last = id
	return nil
}

func (p *confirmationProvider) List(ctx context.Context, pool string) ([]provider.Resource, error) {
	if p.mode == confirmListError {
		return nil, errBoom
	}
	resources, err := p.Provider.List(ctx, pool)
	if err == nil && p.last != "" && !slices.ContainsFunc(resources, p.belongsToLast) {
		p.proofs[p.last] = true
	}
	p.last = ""
	return resources, err
}

func (p *confirmationProvider) belongsToLast(r provider.Resource) bool {
	return r.Labels[provider.LabelSession] == p.last
}

func (s *EngineSuite) TestEmptyProviderListingDoesNotConfirmFailedReclaim() {
	f := s.setupRun()
	backend := confirmationProvider{
		Provider: f.provider,
		mode:     confirmReclaimError,
		proofs:   map[string]bool{},
	}
	f.eng.provider = &backend
	adm, err := f.eng.RunWithResult(s.T().Context(), runKey, completedRunJob)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Empty(f.provider.Snapshot())
	s.Require().Contains(f.eng.openChannels, adm.Session.ID)
	s.Equal(session.StateReclaiming, s.load(adm.Session.ID).State)
	s.Contains(f.eng.expiries, adm.Session.ID)

	backend.mode = confirmListError
	s.now = time.Now().Add(time.Minute)
	_, err = f.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	s.Require().Contains(f.eng.openChannels, adm.Session.ID)
	s.Equal(session.StateReclaiming, s.load(adm.Session.ID).State)

	backend.mode = confirmNormal
	s.now = s.now.Add(time.Minute)
	_, err = f.eng.Sweep(s.T().Context())
	s.Require().NoError(err)
	s.Empty(f.eng.openChannels)
	s.Empty(f.eng.expiries)
	s.Equal(session.StateDeleted, s.load(adm.Session.ID).State)
}

type invariantTrial struct {
	f       runFixture
	store   *ttlWriteStore
	backend *confirmationProvider
	rng     *rand.ChaCha8
}

func (s *EngineSuite) TestFailureInterleavingsKeepTicketBoundAndRequireConfirmation() {
	for _, seed := range []uint64{41, 7313, 5549} {
		s.Run(fmt.Sprint(seed), func() {
			s.setupWithLimits(session.Limits{MaxConcurrent: 1, MaxQueued: 1})
			trial := s.newInvariantTrial(seed)
			for step := range 24 {
				s.runInvariantStep(trial, step)
				s.assertLifecycleInvariants(trial)
			}
			_ = trial.f.eng.Shutdown(s.T().Context())
			s.assertLifecycleInvariants(trial)
		})
	}
}

func (s *EngineSuite) newInvariantTrial(seed uint64) invariantTrial {
	f := s.setupRun()
	store := &ttlWriteStore{Store: s.store}
	backend := &confirmationProvider{Provider: f.provider, proofs: map[string]bool{}}
	f.eng.store, f.eng.provider, f.eng.ttl = store, backend, time.Minute
	var key [32]byte
	binary.LittleEndian.PutUint64(key[:], seed)
	return invariantTrial{f: f, store: store, backend: backend, rng: rand.NewChaCha8(key)}
}

func (s *EngineSuite) runInvariantStep(trial invariantTrial, step int) {
	ctx := s.T().Context()
	f, rng := trial.f, trial.rng
	faults := []string{
		"",
		"",
		writeEndIntent,
		writeEndSynced,
		writeAttempt,
		writeDeleted,
		readAndList,
	}
	trial.store.blocked = faults[rng.Uint64()%uint64(len(faults))]
	trial.backend.mode = int(rng.Uint64() % 3)
	switch rng.Uint64() % 4 {
	case 0:
		s.now = s.now.Add(time.Minute)
		_, _ = f.eng.Sweep(ctx)
	case 1:
		s.now = time.Now()
		trial.store.blocked = ""
		_, _ = f.eng.Sweep(ctx)
	default:
		s.runInvariantJob(f.eng, step)
	}
}

func (s *EngineSuite) runInvariantJob(eng *Engine, step int) {
	jobCtx, expire := context.WithCancelCause(s.T().Context())
	defer expire(nil)
	_, _ = eng.RunWithResult(
		jobCtx,
		fmt.Sprintf("trial-%d", step),
		func(ctx context.Context, id string) (JobResult, error) {
			expire(errSessionTTL)
			return completedRunJob(ctx, id)
		},
	)
}

func (s *EngineSuite) assertLifecycleInvariants(trial invariantTrial) {
	eng := trial.f.eng
	s.LessOrEqual(len(eng.expiries), 1)
	handedOff := make(map[string]bool)
	for _, call := range s.fake.Calls() {
		if call.Method == providertest.MethodSpawn {
			handedOff[call.Session] = true
		}
	}
	rows, err := s.store.List()
	s.Require().NoError(err)
	for _, row := range rows {
		if handedOff[row.ID] && row.State == session.StateDeleted {
			s.True(trial.backend.proofs[row.ID], "deleted without both confirmations: %s", row.ID)
		}
	}
	for id, expiry := range eng.expiries {
		s.True(handedOff[id], "ticket has no Spawn handoff: %s", id)
		if expiry.removed {
			s.True(
				trial.backend.proofs[id],
				"ticket released its channel without confirmation: %s",
				id,
			)
		}
	}
}
