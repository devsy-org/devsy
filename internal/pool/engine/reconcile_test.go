//go:build !windows

package engine

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/devsy-org/devsy/internal/pool/audit"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
)

const eventReclaim = "session.reclaim"

// restartStates is every state a restart can find, with the state it must
// leave each session in once Reconcile returns.
var restartStates = []struct {
	from session.State
	want session.State
}{
	{session.StateSpawning, session.StateReclaiming},
	{session.StateReady, session.StateReclaiming},
	{session.StateBusy, session.StateReclaiming},
	{session.StateIdle, session.StateReclaiming},
	{session.StateFailed, session.StateReclaiming},
	{session.StateReclaiming, session.StateReclaiming},
	{session.StateOrphaned, session.StateOrphaned},
	{session.StateDeleted, session.StateDeleted},
	{session.StateQueued, session.StateQueued},
}

func (s *EngineSuite) seedRestart() map[string]session.State {
	s.T().Helper()
	want := make(map[string]session.State)
	for _, c := range restartStates {
		cur := s.sessionIn(c.from)
		want[cur.ID] = c.want
	}
	return want
}

func (s *EngineSuite) states() map[string]session.State {
	s.T().Helper()
	all, err := s.store.List()
	s.Require().NoError(err)
	got := make(map[string]session.State)
	for _, cur := range all {
		got[cur.ID] = cur.State
	}
	return got
}

func (s *EngineSuite) workspace(name string, labels map[string]string) provider.Resource {
	return provider.Resource{Kind: kindWorkspace, Name: name, Labels: labels}
}

func (s *EngineSuite) TestReconcileEndsWhatTheRestartCutOff() {
	want := s.seedRestart()
	report, err := s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	s.Equal(Report{Sessions: 9, Failed: 3}, report)
	s.Equal(want, s.states())

	events := s.events()
	s.Equal("pool.start", events[0].Type)
	s.Empty(events[0].Session)
	s.InDelta(9, events[0].Data["devsy.pool.sessions_loaded"], 0)
	s.InDelta(3, events[0].Data["devsy.pool.sessions_failed"], 0)
	s.InDelta(0, events[0].Data["devsy.pool.orphans_found"], 0)
	ends := 0
	for _, ev := range events[1:] {
		s.Equal("session.end", ev.Type)
		s.Equal("pool_restart", ev.Data["devsy.session.end_reason"])
		ends++
	}
	s.Equal(4, ends, "spawning, ready, busy and idle; failed already ended")
	for id, state := range want {
		if state == session.StateReclaiming && s.load(id).Reason == "pool_restart" {
			continue
		}
		s.NotEqual("pool_restart", s.load(id).Reason, id)
	}
}

func (s *EngineSuite) TestReconcileTwiceChangesNothingTheSecondTime() {
	s.seedRestart()
	_, err := s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	before, count := s.states(), len(s.events())
	report, err := s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	s.Equal(Report{Sessions: 9}, report)
	s.Equal(before, s.states())
	s.Len(s.events(), count+1, "only the second pool.start")
}

func (s *EngineSuite) TestReconcileWritesNothingWhenPoolStartCannotBeAudited() {
	s.seedRestart()
	before := s.states()
	s.spy.err = errBoom
	_, err := s.eng.Reconcile(context.Background())
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Equal(before, s.states())
	s.Empty(s.fake.Calls()[1:], "only the listing ran")
}

func (s *EngineSuite) TestReconcileStopsWhenASessionEventCannotBeAudited() {
	cur := s.sessionIn(session.StateBusy)
	writes := 0
	s.spy.onWrite = func() {
		writes++
		if writes == 2 {
			s.spy.err = errBoom
		}
	}
	_, err := s.eng.Reconcile(context.Background())
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Equal(session.StateBusy, s.load(cur.ID).State)
}

func (s *EngineSuite) TestReconcileReclaimsResourcesWithoutALiveRecord() {
	done := s.sessionIn(session.StateDeleted)
	live := s.sessionIn(session.StateQueued)
	gone, err := session.NewID(testPool)
	s.Require().NoError(err)
	s.spawn(gone)
	s.spawn(done.ID)
	s.spawn(live.ID)
	s.fake.Add(s.workspace("no-session", s.poolLabels("")))
	s.fake.Add(s.workspace("lookalike", s.poolLabels(live.ID+"x")))
	s.fake.Add(s.workspace("unlabelled", nil))
	s.fake.Add(s.workspace("foreign", map[string]string{
		provider.LabelPool: otherPool, provider.LabelSession: gone,
	}))

	report, err := s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	s.Equal(6, report.Orphans, "two resources each for two sessions and two stray objects")
	s.InDelta(6, s.events()[0].Data["devsy.pool.orphans_found"], 0)
	var left []string
	for _, r := range s.fake.Snapshot() {
		left = append(left, r.Name)
	}
	s.ElementsMatch([]string{
		"unlabelled", "foreign",
		s.nameOf(live.ID, kindWorkspace), s.nameOf(live.ID, kindNetwork),
	}, left)

	reclaims := map[string]recordedEvent{}
	for _, ev := range s.events() {
		if ev.Type == eventReclaim {
			reclaims[ev.Session] = ev
		}
	}
	s.Len(reclaims, 2)
	for _, id := range []string{gone, done.ID} {
		s.Equal("deleted", reclaims[id].Data["devsy.reclaim.result"])
		s.Equal(true, reclaims[id].Data["devsy.reclaim.orphaned"])
		s.InDelta(1, reclaims[id].Data["devsy.reclaim.attempts"], 0)
	}
	deletes := 0
	for _, c := range s.fake.Calls() {
		if c.Method == providertest.MethodDelete {
			s.NotEmpty(c.Resource.UID)
			deletes++
		}
	}
	s.Equal(2, deletes)
}

func (s *EngineSuite) nameOf(id, kind string) string {
	s.T().Helper()
	for _, r := range s.fake.Snapshot() {
		if r.Kind == kind && r.Labels[provider.LabelSession] == id {
			return r.Name
		}
	}
	s.FailNow("no resource", "%s %s", kind, id)
	return ""
}

func (s *EngineSuite) TestReconcileReportsAnOrphanThatCannotBeRemoved() {
	cur := s.sessionIn(session.StateReady)
	s.fake.Add(s.workspace("no-session", s.poolLabels("")))
	s.fake.SetError(providertest.MethodDelete, errBoom)
	_, err := s.eng.Reconcile(context.Background())
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Equal(session.StateReclaiming, s.load(cur.ID).State, "the sessions are still ended")
	for _, call := range s.fake.Calls() {
		s.NotEqual(providertest.MethodReleaseShared, call.Method)
	}
}

func (s *EngineSuite) TestReconcileReleasesSharedOnceAfterRemovingOrphans() {
	s.fake.Add(s.workspace("stray", s.poolLabels("")))
	s.fake.Add(
		provider.Resource{Kind: provider.RoleProbe, Name: "stray-probe", Labels: s.poolLabels("")},
	)
	s.fake.Add(
		provider.Resource{
			Kind:   provider.RoleSidecar,
			Name:   "stray-sidecar",
			Labels: s.poolLabels(""),
		},
	)
	s.fake.Add(
		provider.Resource{Kind: kindNetwork, Name: "stray-network", Labels: s.poolLabels("")},
	)
	report, err := s.eng.Reconcile(s.T().Context())
	s.Require().NoError(err)
	s.Equal(Report{Orphans: 4}, report)
	calls := s.fake.Calls()
	s.Require().Len(calls, 6)
	s.Equal(providertest.MethodList, calls[0].Method)
	for _, call := range calls[1:5] {
		s.Equal(providertest.MethodDelete, call.Method)
	}
	s.Equal(kindNetwork, calls[4].Resource.Kind)
	s.Equal(providertest.Call{Method: providertest.MethodReleaseShared, Pool: testPool}, calls[5])
}

func (s *EngineSuite) TestReconcileReturnsSharedReleaseErrorAsIncomplete() {
	s.fake.FailNext(providertest.MethodReleaseShared, errBoom)
	_, err := s.eng.Reconcile(s.T().Context())
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.ErrorIs(err, errBoom)
}

func (s *EngineSuite) TestReconcileAcceptsAnInUseSharedResource() {
	s.fake.FailNext(
		providertest.MethodReleaseShared,
		fmt.Errorf("bridge release: %w", provider.ErrSharedInUse),
	)
	report, err := s.eng.Reconcile(s.T().Context())
	s.Require().NoError(err)
	s.Equal(Report{}, report)
	s.Contains(
		s.fake.Calls(),
		providertest.Call{Method: providertest.MethodReleaseShared, Pool: testPool},
	)
}

func (s *EngineSuite) TestReconcileChangesNothingWhenTheListingFails() {
	s.seedRestart()
	before := s.states()
	s.fake.SetError(providertest.MethodList, errBoom)
	_, err := s.eng.Reconcile(context.Background())
	s.Require().ErrorIs(err, errBoom)
	s.Equal(before, s.states())
	s.Empty(s.events())

	s.fake.SetError(providertest.MethodList, nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = s.eng.Reconcile(ctx)
	s.Require().ErrorIs(err, context.Canceled)
	s.Equal(before, s.states())
}

func (s *EngineSuite) TestReconcileRefusesSessionsFromAnotherPool() {
	cur := s.sessionIn(session.StateBusy)
	s.spawn(cur.ID)
	s.fake.Add(s.workspace("no-session", s.poolLabels("")))
	eng, err := New(Config{
		Pool: otherPool, Store: s.store, Audit: s.spy, Provider: s.fake,
		Now: func() time.Time { return s.now },
	})
	s.Require().NoError(err)
	_, err = eng.Reconcile(context.Background())
	s.Require().ErrorIs(err, ErrForeignPool)
	s.Equal(session.StateBusy, s.load(cur.ID).State)
	s.Empty(s.events())
	s.Len(s.fake.Snapshot(), 3)
}

func (s *EngineSuite) TestSweepReclaimsDueSessionsAndReportsTheNextWake() {
	due := s.sessionIn(session.StateReclaiming)
	retry := s.sessionIn(session.StateOrphaned)
	queued := s.sessionIn(session.StateQueued)
	for _, id := range []string{due.ID, retry.ID} {
		s.spawn(id)
	}
	s.now = retry.Updated
	s.fake.SetError(providertest.MethodReclaim, errBoom)
	_, err := s.eng.Reclaim(context.Background(), retry.ID)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.fake.SetError(providertest.MethodReclaim, nil)

	next, err := s.eng.Sweep(context.Background())
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, s.load(due.ID).State)
	s.Equal(session.StateOrphaned, s.load(retry.ID).State, "not due yet")
	s.Equal(queued, s.load(queued.ID))
	s.True(next.Equal(Due(s.load(retry.ID))), "next=%v due=%v", next, Due(s.load(retry.ID)))

	s.now = next
	next, err = s.eng.Sweep(context.Background())
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, s.load(retry.ID).State)
	s.True(next.IsZero())
}

func (s *EngineSuite) TestSweepReportsAReclaimAuditFailure() {
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	s.now = cur.Updated
	s.spy.err = errBoom
	_, err := s.eng.Sweep(context.Background())
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Equal(session.StateReclaiming, s.load(cur.ID).State)
}

func (s *EngineSuite) TestSweepResumesQueuedEndAfterAuditOutage() {
	head := s.sessionIn(session.StateQueued)
	waiting := s.sessionIn(session.StateQueued)
	outage := true
	s.eng.auditor = auditFunc(func(ev audit.Event) error {
		if outage {
			return errBoom
		}
		return s.spy.next.Write(ev)
	})
	_, err := s.eng.BeginReclaim(head.ID, EndInterrupted)
	s.Require().ErrorIs(err, ErrAuditFailed)
	_, promoted, err := s.store.Promote()
	s.Require().ErrorIs(err, session.ErrStateConflict)
	s.False(promoted)

	retry, err := s.eng.Sweep(context.Background())
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Empty(s.events())

	outage = false
	s.now = retry
	wake, err := s.eng.Sweep(context.Background())
	s.Require().NoError(err)
	got := s.load(head.ID)
	s.Require().Equal(session.StateReclaiming, got.State)
	s.Equal(Due(got), wake)
	s.assertSingleEnd(got, EndInterrupted)
	next, promoted, err := s.store.Promote()
	s.Require().NoError(err)
	s.True(promoted)
	s.Equal(waiting.ID, next.ID)
}

func (s *EngineSuite) TestAnInterruptedPoolEndsWithNoSessionLeftBehind() {
	want := s.seedRestart()
	for id := range want {
		s.spawn(id)
	}
	_, err := s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	for range 12 {
		s.now = s.now.Add(10 * time.Minute)
		_, err = s.eng.Sweep(context.Background())
		s.Require().NoError(err)
	}
	for id, state := range s.states() {
		if want[id] == session.StateQueued {
			s.Equal(session.StateQueued, state)
			continue
		}
		s.Equal(session.StateDeleted, state, id)
	}
	for _, r := range s.fake.Snapshot() {
		owner := want[r.Labels[provider.LabelSession]]
		s.Equal(session.StateQueued, owner, "only a queued session may hold resources")
	}
}

// nthTransitionFails fails the nth Transition call and delegates the rest.
type nthTransitionFails struct {
	*session.Store
	n, calls int
}

func (f *nthTransitionFails) Transition(
	id string, from, to session.State, reason string,
) (session.Session, error) {
	f.calls++
	if f.calls == f.n {
		return session.Session{}, errBoom
	}
	return f.Store.Transition(id, from, to, reason)
}

func (s *EngineSuite) TestReconcileStopsAtAHardErrorInEitherPhase() {
	// Both sessions are failed first, then both begin reclaiming.
	for n, wantFailed := range map[int]int{1: 0, 2: 1, 3: 2} {
		s.SetupTest()
		s.sessionIn(session.StateBusy)
		s.sessionIn(session.StateBusy)
		store := &nthTransitionFails{Store: s.store, n: n}
		_, err := s.build(store).Reconcile(context.Background())
		s.Require().ErrorIs(err, errBoom, "transition %d", n)
		counts := map[session.State]int{}
		for _, state := range s.states() {
			counts[state]++
		}
		s.Equal(wantFailed, counts[session.StateFailed], "transition %d", n)
		s.Equal(2-wantFailed, counts[session.StateBusy], "transition %d", n)
		s.Zero(counts[session.StateReclaiming], "later work is untouched")
	}
}

func (s *EngineSuite) TestAFailedPoolStartAuditChangesNothingAndDeletesNothing() {
	s.seedRestart()
	s.fake.Add(s.workspace("no-session", s.poolLabels("")))
	before := s.states()
	writes := 0
	s.spy.onWrite = func() {
		writes++
		s.spy.err = nil
		if writes == 1 {
			s.spy.err = errBoom
		}
	}
	_, err := s.eng.Reconcile(context.Background())
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Equal(1, writes, "nothing is written after the failed pool.start")
	s.Equal(before, s.states())
	s.Len(s.fake.Snapshot(), 1)
}

func (s *EngineSuite) TestReconcileStopsWhenTheContextIsCanceledDuringPoolStart() {
	first := s.sessionIn(session.StateBusy)
	ctx, cancel := context.WithCancel(context.Background())
	s.spy.onWrite = cancel
	_, err := s.eng.Reconcile(ctx)
	s.Require().ErrorIs(err, context.Canceled)
	s.Equal(session.StateBusy, s.load(first.ID).State)
}

func (s *EngineSuite) TestReconcileStartsNoDeleteAfterACancelDuringPoolStart() {
	s.fake.Add(s.workspace("no-session", s.poolLabels("")))
	ctx, cancel := context.WithCancel(context.Background())
	s.spy.onWrite = cancel
	_, err := s.eng.Reconcile(ctx)
	s.Require().ErrorIs(err, context.Canceled)
	for _, c := range s.fake.Calls() {
		s.NotEqual(providertest.MethodDelete, c.Method)
	}
	s.Len(s.fake.Snapshot(), 1)
}

func (s *EngineSuite) TestReconcileReportsACancelOnAPoolWithNothingToDo() {
	ctx, cancel := context.WithCancel(context.Background())
	s.spy.onWrite = cancel
	_, err := s.eng.Reconcile(ctx)
	s.Require().ErrorIs(err, context.Canceled)
}

func (s *EngineSuite) TestReconcileReturnsCancellationFromAnOrphanDelete() {
	s.fake.Add(s.workspace("no-session", s.poolLabels("")))
	ctx, cancel := context.WithCancel(context.Background())
	s.fake.SetHook(func(_ context.Context, c providertest.Call) {
		if c.Method == providertest.MethodDelete {
			cancel()
		}
	})
	_, err := s.eng.Reconcile(ctx)
	s.Require().ErrorIs(err, context.Canceled)
	s.Require().NotErrorIs(err, ErrReclaimIncomplete)
	s.Len(s.fake.Snapshot(), 1)
}

func (s *EngineSuite) TestAStrayThatWasRelabelledToALiveSessionIsKept() {
	live := s.sessionIn(session.StateQueued)
	s.fake.Add(s.workspace("stray", s.poolLabels("")))
	s.fake.SetHook(func(_ context.Context, c providertest.Call) {
		if c.Method != providertest.MethodDelete {
			return
		}
		relabelled := c.Resource
		relabelled.Labels = s.poolLabels(live.ID)
		s.fake.Add(relabelled)
	})
	_, err := s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	left := s.fake.Snapshot()
	s.Require().Len(left, 1)
	s.Equal(live.ID, left[0].Labels[provider.LabelSession])
}

func (s *EngineSuite) TestSweepReturnsCancellationWhenOnlyABackedOffSessionWaits() {
	cur := s.sessionIn(session.StateOrphaned)
	s.spawn(cur.ID)
	s.now = cur.Updated
	s.fake.SetError(providertest.MethodReclaim, errBoom)
	_, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err = s.eng.Sweep(ctx)
	s.Require().ErrorIs(err, context.Canceled)
}

func (s *EngineSuite) TestSweepReturnsACancellationThatArrivedDuringTheLastAttempt() {
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	s.now = cur.Updated
	ctx, cancel := context.WithCancel(context.Background())
	s.spy.onWrite = cancel
	_, err := s.eng.Sweep(ctx)
	s.Require().ErrorIs(err, context.Canceled)
	s.Equal(session.StateDeleted, s.load(cur.ID).State, "the attempt in flight finished")
}

func (s *EngineSuite) TestSweepContinuesPastAnIncompleteAttemptAndReportsTheEarliestRetry() {
	a := s.sessionIn(session.StateReclaiming)
	b := s.sessionIn(session.StateReclaiming)
	s.spawn(a.ID)
	s.spawn(b.ID)
	s.now = b.Updated.Add(time.Hour)
	s.fake.SetError(providertest.MethodReclaim, errBoom)
	next, err := s.eng.Sweep(context.Background())
	s.Require().NoError(err)
	s.Equal(1, s.load(a.ID).Attempts)
	s.Equal(1, s.load(b.ID).Attempts, "the pass went on after the first failure")
	earliest := Due(s.load(a.ID))
	if d := Due(s.load(b.ID)); d.Before(earliest) {
		earliest = d
	}
	s.True(next.Equal(earliest), "next=%v want=%v", next, earliest)
	s.False(errors.Is(err, ErrReclaimIncomplete))
}

// listHook runs after once, right after the first List returns, so a test can
// change the store behind a listing that is already stale.
type listHook struct {
	*session.Store
	after func()
}

func (l *listHook) List() ([]session.Session, error) {
	got, err := l.Store.List()
	if l.after != nil {
		run := l.after
		l.after = nil
		run()
	}
	return got, err
}

type listFails struct{ *session.Store }

func (listFails) List() ([]session.Session, error) { return nil, errBoom }

func (s *EngineSuite) orphanID() string {
	s.T().Helper()
	id, err := session.NewID(testPool)
	s.Require().NoError(err)
	s.spawn(id)
	return id
}

func (s *EngineSuite) reclaimEvents(id string) []recordedEvent {
	s.T().Helper()
	var out []recordedEvent
	for _, ev := range s.events() {
		if ev.Type == eventReclaim && ev.Session == id {
			out = append(out, ev)
		}
	}
	return out
}

func (s *EngineSuite) TestAnOrphanSessionIsAuditedBeforeItsResourcesGo() {
	id := s.orphanID()
	var before []recordedEvent
	s.fake.SetHook(func(_ context.Context, c providertest.Call) {
		if c.Method == providertest.MethodReclaim {
			before = s.reclaimEvents(id)
		}
	})
	_, err := s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	s.Require().Len(before, 1, "one event exists when the provider is first asked to remove")
	s.Equal("partial", before[0].Data["devsy.reclaim.result"])
	s.ElementsMatch([]any{kindContainer, kindNetwork}, before[0].Data["devsy.reclaim.remaining"])
	s.Equal(true, before[0].Data["devsy.reclaim.orphaned"])

	all := s.reclaimEvents(id)
	s.Require().Len(all, 2)
	s.Equal("deleted", all[1].Data["devsy.reclaim.result"])
	s.Empty(s.fake.Snapshot())
}

func (s *EngineSuite) TestAnOrphanAuditFailureRemovesNothingAndTheNextPassRetries() {
	id := s.orphanID()
	writes := 0
	s.spy.onWrite = func() {
		writes++
		s.spy.err = nil
		if writes == 2 {
			s.spy.err = errBoom
		}
	}
	_, err := s.eng.Reconcile(context.Background())
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Len(s.fake.Snapshot(), 2, "the resources are still there")
	s.Zero(s.reclaimCalls())
	s.Empty(s.reclaimEvents(id))

	s.spy.onWrite, s.spy.err = nil, nil
	_, err = s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	s.Empty(s.fake.Snapshot())
	events := s.reclaimEvents(id)
	s.Require().Len(events, 2)
	s.Equal("deleted", events[1].Data["devsy.reclaim.result"])
}

func (s *EngineSuite) TestACancelAfterTheOrphanAuditLeavesTheResourcesForTheNextPass() {
	id := s.orphanID()
	ctx, cancel := context.WithCancel(context.Background())
	s.fake.SetHook(func(_ context.Context, c providertest.Call) {
		if c.Method == providertest.MethodReclaim {
			cancel()
		}
	})
	_, err := s.eng.Reconcile(ctx)
	s.Require().ErrorIs(err, context.Canceled)
	s.Len(s.fake.Snapshot(), 2)
	s.Len(s.reclaimEvents(id), 1, "only the first event was written")

	s.fake.SetHook(nil)
	_, err = s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	s.Empty(s.fake.Snapshot())
	s.Len(s.reclaimEvents(id), 3, "the first event is written again, then the outcome")
}

func (s *EngineSuite) TestACancelBetweenRemovalAndTheOutcomeKeepsTheFirstEvent() {
	id := s.orphanID()
	ctx, cancel := context.WithCancel(context.Background())
	lists := 0
	s.fake.SetHook(func(_ context.Context, c providertest.Call) {
		if c.Method == providertest.MethodList {
			lists++
			if lists == 2 {
				cancel()
			}
		}
	})
	_, err := s.eng.Reconcile(ctx)
	s.Require().ErrorIs(err, context.Canceled)
	s.Empty(s.fake.Snapshot(), "the removal had finished")
	events := s.reclaimEvents(id)
	s.Require().Len(events, 1, "no outcome event after the cancel")
	s.Equal("partial", events[0].Data["devsy.reclaim.result"])

	_, err = s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	s.Len(s.reclaimEvents(id), 1, "no later pass writes the outcome")
}

func (s *EngineSuite) TestAnOutcomeAuditFailureAfterRemovalKeepsOnlyTheFirstEvent() {
	id := s.orphanID()
	writes := 0
	s.spy.onWrite = func() {
		writes++
		s.spy.err = nil
		if writes == 3 {
			s.spy.err = errBoom
		}
	}
	_, err := s.eng.Reconcile(context.Background())
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Empty(s.fake.Snapshot(), "the removal had finished")
	events := s.reclaimEvents(id)
	s.Require().Len(events, 1)
	s.Equal("partial", events[0].Data["devsy.reclaim.result"])

	s.spy.onWrite, s.spy.err = nil, nil
	_, err = s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	s.Len(s.reclaimEvents(id), 1, "no later pass writes the outcome")
}

func (s *EngineSuite) TestAnOrphanSessionThatCannotBeRemovedIsReported() {
	id := s.orphanID()
	s.fake.SetError(providertest.MethodReclaim, errBoom)
	_, err := s.eng.Reconcile(context.Background())
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	events := s.reclaimEvents(id)
	s.Require().Len(events, 2)
	s.Equal("partial", events[1].Data["devsy.reclaim.result"])
	s.Len(s.fake.Snapshot(), 2)
}

func (s *EngineSuite) TestACancelDuringPoolStartLeavesAnOrphanSessionAlone() {
	id := s.orphanID()
	ctx, cancel := context.WithCancel(context.Background())
	s.spy.onWrite = cancel
	_, err := s.eng.Reconcile(ctx)
	s.Require().ErrorIs(err, context.Canceled)
	s.Empty(s.reclaimEvents(id))
	s.Len(s.fake.Snapshot(), 2)
	s.Zero(s.reclaimCalls())
}

func (s *EngineSuite) TestOrphanSessionsAreReclaimedInIDOrder() {
	var ids []string
	for range 8 {
		id, err := session.NewID(testPool)
		s.Require().NoError(err)
		ids = append(ids, id)
	}
	slices.Sort(ids)
	// The engine groups orphans in a map and the fake lists by name, so neither
	// gives ID order. Names run opposite to the IDs, and with 8 orphans an
	// unsorted pass matches by chance about once in 40000 runs.
	for i, id := range ids {
		s.fake.Add(s.workspace(fmt.Sprintf("w-%d", len(ids)-i), s.poolLabels(id)))
	}
	_, err := s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	var order []string
	for _, ev := range s.events() {
		if ev.Type == eventReclaim && !slices.Contains(order, ev.Session) {
			order = append(order, ev.Session)
		}
	}
	s.Equal(ids, order)
}

func (s *EngineSuite) TestReconcileSkipsASessionThatChangedAfterTheListing() {
	cur := s.sessionIn(session.StateBusy)
	store := &listHook{Store: s.store, after: func() {
		_, err := s.store.Transition(cur.ID, session.StateBusy, session.StateFailed, "failed")
		s.Require().NoError(err)
		_, err = s.store.Transition(cur.ID, session.StateFailed, session.StateReclaiming, "failed")
		s.Require().NoError(err)
	}}
	_, err := s.build(store).Reconcile(context.Background())
	s.Require().NoError(err, "a session that moved on is skipped")
	s.Equal(session.StateReclaiming, s.load(cur.ID).State)
	for _, ev := range s.events() {
		s.NotEqual("session.end", ev.Type)
	}
}

func (s *EngineSuite) TestSweepStopsWhenTheSessionsCannotBeListed() {
	_, err := s.build(listFails{Store: s.store}).Sweep(context.Background())
	s.Require().ErrorIs(err, errBoom)
}

func (s *EngineSuite) TestSweepSkipsASessionAnotherCallerAlreadyFinished() {
	stale := s.sessionIn(session.StateReclaiming)
	other := s.sessionIn(session.StateReclaiming)
	s.spawn(stale.ID)
	s.spawn(other.ID)
	s.now = other.Updated
	store := &listHook{Store: s.store, after: func() {
		_, err := s.store.Transition(stale.ID, session.StateReclaiming, session.StateDeleted, "ttl")
		s.Require().NoError(err)
	}}
	_, err := s.build(store).Sweep(context.Background())
	s.Require().NoError(err, "a stale listing is not an error")
	s.Equal(session.StateDeleted, s.load(other.ID).State, "the rest of the pass still ran")
}

func (s *EngineSuite) TestTheOrphanPhaseHoldsTheEngineLock() {
	s.orphanID()
	s.fake.Add(s.workspace("stray", s.poolLabels("")))
	held := map[providertest.Method]bool{}
	s.fake.SetHook(func(_ context.Context, c providertest.Call) {
		if c.Method != providertest.MethodReclaim && c.Method != providertest.MethodDelete {
			return
		}
		got := s.eng.mu.TryLock()
		if got {
			s.eng.mu.Unlock()
		}
		held[c.Method] = !got
	})
	_, err := s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	s.Equal(map[providertest.Method]bool{
		providertest.MethodReclaim: true, providertest.MethodDelete: true,
	}, held, "Reclaim and Delete both run under the lock")
}
