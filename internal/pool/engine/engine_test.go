//go:build !windows

package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/internal/pool/audit"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/provider/providertest"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/stretchr/testify/suite"
)

const (
	testPool    = "pool"
	testVersion = "sha256:0000000000000000000000000000000000000000000000000000000000000001"
)

// orphanAfter is written out so a changed MaxFailures fails a test.
const orphanAfter = 5

const (
	otherPool     = "other"
	kindWorkspace = "workspace"
	kindNetwork   = "network"
)

var errBoom = errors.New("boom")

type recordedEvent struct {
	ID      string         `json:"id"`
	TS      string         `json:"ts"`
	Type    string         `json:"type"`
	Session string         `json:"session"`
	Data    map[string]any `json:"data"`
}

// spyAuditor lets a test see the world at the moment an event is written.
type spyAuditor struct {
	mu      sync.Mutex
	written map[string]bool
	next    Auditor
	err     error
	onWrite func()
}

func (a *spyAuditor) Write(e audit.Event) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.written[e.ID] {
		return nil
	}
	if a.onWrite != nil {
		a.onWrite()
	}
	if a.err != nil {
		return a.err
	}
	if err := a.next.Write(e); err != nil {
		return err
	}
	if e.ID != "" {
		a.written[e.ID] = true
	}
	return nil
}

type failingStore struct {
	*session.Store
	err error
}

func (f failingStore) Transition(
	string, session.State, session.State, string,
) (session.Session, error) {
	return session.Session{}, f.err
}

type failingEndStore struct{ *session.Store }

func (failingEndStore) RecordEndResult(string, session.EndResult) (session.Session, error) {
	return session.Session{}, errBoom
}

type auditFunc func(audit.Event) error

func (f auditFunc) Write(e audit.Event) error { return f(e) }

// setupPaths is how the helper store walks a new session to each state.
var setupPaths = map[session.State][]session.State{
	session.StateSpawning:   nil,
	session.StateReady:      {session.StateReady},
	session.StateBusy:       {session.StateReady, session.StateBusy},
	session.StateIdle:       {session.StateReady, session.StateBusy, session.StateIdle},
	session.StateFailed:     {session.StateFailed},
	session.StateReclaiming: {session.StateReclaiming},
	session.StateOrphaned:   {session.StateReclaiming, session.StateOrphaned},
	session.StateDeleted:    {session.StateReclaiming, session.StateDeleted},
}

type EngineSuite struct {
	suite.Suite
	store       *session.Store
	lock        *session.Lock
	spy         *spyAuditor
	fake        *providertest.Fake
	eng         *Engine
	now         time.Time
	auditDir    string
	sessionsDir string
	keys        int
}

func TestEngineSuite(t *testing.T) { suite.Run(t, new(EngineSuite)) }

func (s *EngineSuite) SetupTest() {
	s.setupWithLimits(session.Limits{MaxConcurrent: 20, MaxQueued: 20})
}

func (s *EngineSuite) TestFailWritesSessionEndBeforeTheStateChanges() {
	for _, state := range []session.State{
		session.StateSpawning, session.StateReady, session.StateBusy, session.StateIdle,
	} {
		cur := s.sessionIn(state)
		var seen session.State
		s.spy.onWrite = func() { seen = s.load(cur.ID).State }
		got, err := s.eng.Fail(cur.ID, EndPoolRestart)
		s.Require().NoError(err, state)
		s.Equal(state, seen, "the state still held at audit time")
		s.Equal(session.StateFailed, got.State)
		s.Equal("pool_restart", got.Reason)
		ev := s.events()[len(s.events())-1]
		s.Equal(envelope.AuditSessionEnd, ev.Type)
		s.Equal(cur.ID, ev.Session)
		s.Equal(string(EndPoolRestart), ev.Data[attrkey.SessionEndReason])
		s.Equal(envelope.FormatTime(got.EndedAt), ev.TS)
		s.InDelta(got.EndedAt.Sub(cur.Created).Milliseconds(), ev.Data[attrkey.DurationMS], 0)
	}
}

func (s *EngineSuite) TestFailRefusesStatesThatCannotFail() {
	for _, state := range []session.State{
		session.StateQueued, session.StateFailed, session.StateReclaiming,
		session.StateOrphaned, session.StateDeleted,
	} {
		cur := s.sessionIn(state)
		_, err := s.eng.Fail(cur.ID, EndFailed)
		s.Require().ErrorIs(err, ErrNotEndable, state)
		s.Equal(cur, s.load(cur.ID))
	}
	s.Empty(s.events())
}

func (s *EngineSuite) TestBeginReclaimFromEveryLiveState() {
	for _, state := range []session.State{
		session.StateQueued, session.StateSpawning, session.StateReady,
		session.StateBusy, session.StateIdle,
	} {
		cur := s.sessionIn(state)
		before := len(s.events())
		got, err := s.eng.BeginReclaim(cur.ID, EndTTL)
		s.Require().NoError(err, state)
		s.Equal(session.StateReclaiming, got.State)
		s.Equal("ttl", got.Reason)
		s.Len(s.events(), before+1, state)
		s.Equal("session.end", s.events()[before].Type)
	}
}

func (s *EngineSuite) TestBeginReclaimAfterFailKeepsTheReasonAndWritesNothing() {
	cur := s.sessionIn(session.StateSpawning)
	_, err := s.eng.Fail(cur.ID, EndPoolRestart)
	s.Require().NoError(err)
	before := len(s.events())
	got, err := s.eng.BeginReclaim(cur.ID, EndTTL)
	s.Require().NoError(err)
	s.Equal(session.StateReclaiming, got.State)
	s.Equal("pool_restart", got.Reason)
	s.Len(s.events(), before)
}

func (s *EngineSuite) TestBeginReclaimRefusesStatesThatAlreadyEnded() {
	for _, state := range []session.State{
		session.StateReclaiming, session.StateOrphaned, session.StateDeleted,
	} {
		cur := s.sessionIn(state)
		_, err := s.eng.BeginReclaim(cur.ID, EndTTL)
		s.Require().ErrorIs(err, ErrNotEndable, state)
		s.Equal(cur, s.load(cur.ID))
	}
	s.Empty(s.events())
}

func (s *EngineSuite) TestAnUnknownEndReasonChangesNothing() {
	cur := s.sessionIn(session.StateReady)
	for _, reason := range []EndReason{"", "bogus", "Pool_Restart"} {
		_, err := s.eng.Fail(cur.ID, reason)
		s.Require().ErrorIs(err, ErrInvalidEndReason)
		_, err = s.eng.BeginReclaim(cur.ID, reason)
		s.Require().ErrorIs(err, ErrInvalidEndReason)
	}
	s.Equal(cur, s.load(cur.ID))
	s.Empty(s.events())
}

func (s *EngineSuite) TestAnAuditFailureKeepsTheStateAndEndIntent() {
	cur := s.sessionIn(session.StateBusy)
	s.spy.err = errBoom
	_, err := s.eng.Fail(cur.ID, EndFailed)
	s.Require().ErrorIs(err, ErrAuditFailed)
	_, err = s.eng.BeginReclaim(cur.ID, EndTTL)
	s.Require().ErrorIs(err, ErrAuditFailed)
	got := s.load(cur.ID)
	s.Equal(cur.State, got.State)
	s.Equal(cur.Reason, got.Reason)
	s.Equal(string(EndFailed), got.EndReason)
	s.False(got.EndedAt.IsZero())
}

func (s *EngineSuite) TestAStoreFailureAfterTheAuditIsReturnedAndNotHidden() {
	cur := s.sessionIn(session.StateReady)
	eng := s.build(failingStore{Store: s.store, err: errBoom})
	_, err := eng.Fail(cur.ID, EndFailed)
	s.Require().ErrorIs(err, errBoom)
	s.Equal(cur.State, s.load(cur.ID).State)
	s.Len(s.events(), 1, "the intent was recorded before the write failed")
}

func (s *EngineSuite) TestReclaimDeletesOnlyTheSessionsResources() {
	cur := s.sessionIn(session.StateReclaiming)
	other := s.sessionIn(session.StateReady)
	s.spawn(cur.ID)
	s.spawn(other.ID)
	s.fake.Add(provider.Resource{Kind: kindWorkspace, Name: "prefix", Labels: map[string]string{
		provider.LabelPool: testPool, provider.LabelSession: cur.ID + "x",
	}})
	s.fake.Add(provider.Resource{Kind: kindWorkspace, Name: "unlabelled"})
	s.now = cur.Updated
	got, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, got.State)
	s.Equal(1, got.Attempts)
	s.Equal("ttl", got.Reason)
	for _, r := range s.fake.Snapshot() {
		s.NotEqual(cur.ID, r.Labels[provider.LabelSession])
	}
	s.Len(s.fake.Snapshot(), 4, "other session, prefix lookalike and unlabelled stay")
	ev := s.events()[0]
	s.Equal("session.reclaim", ev.Type)
	s.Equal(cur.ID, ev.Session)
	s.Equal("deleted", ev.Data["devsy.reclaim.result"])
	s.InDelta(1, ev.Data["devsy.reclaim.attempts"], 0)
	s.Equal(false, ev.Data["devsy.reclaim.orphaned"])
	s.NotContains(ev.Data, "devsy.reclaim.remaining")
}

// refusalShapes are the error shapes the Docker provider returns: a wrapped
// sentinel for another root, a joined one for a lost lock, and a joined cause
// when the ownership check itself failed.
func refusalShapes() map[string]error {
	return map[string]error{
		"another root": fmt.Errorf(
			"%w: pool %q objects carry root %s, this provider's root is %s",
			provider.ErrPoolRoot, testPool, "00112233445566ff", "0123456789abcdef"),
		"pool lock not held": errors.Join(session.ErrPoolLocked, errors.New("lock lost")),
		"invalid session":    provider.ErrInvalidSession,
		"ownership unverified": errors.Join(
			provider.ErrOwnershipUnverified, errors.New("docker unreachable")),
	}
}

func (s *EngineSuite) TestReclaimRefusedForOwnershipIsFailedNotDeleted() {
	for name, refusal := range refusalShapes() {
		s.Run(name, func() {
			s.SetupTest()
			cur := s.sessionIn(session.StateReclaiming)
			labels := map[string]string{
				provider.LabelPool: otherPool, provider.LabelSession: cur.ID,
			}
			s.fake.Add(provider.Resource{Kind: kindWorkspace, Name: "foreign", Labels: labels})
			s.fake.SetError(providertest.MethodReclaim, refusal)
			before := s.fake.Snapshot()
			s.now = cur.Updated
			got, err := s.eng.Reclaim(context.Background(), cur.ID)
			s.Require().ErrorIs(err, ErrReclaimIncomplete)
			s.Equal(session.StateReclaiming, got.State)
			s.Equal(session.StateReclaiming, s.load(cur.ID).State)
			s.Equal(1, got.Attempts)
			ev := s.events()[0]
			s.Equal("failed", ev.Data["devsy.reclaim.result"])
			s.Equal(false, ev.Data["devsy.reclaim.orphaned"])
			s.ElementsMatch(before, s.fake.Snapshot(), "nothing is removed")
		})
	}
}

func (s *EngineSuite) TestReclaimBacksOffAndPersistsEachAttempt() {
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	s.fake.SetError(providertest.MethodReclaim, errBoom)
	s.now = cur.Updated
	got, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Equal(1, got.Attempts)
	ev := s.events()[0]
	s.Equal("partial", ev.Data["devsy.reclaim.result"])
	s.ElementsMatch([]any{kindContainer, kindNetwork}, ev.Data["devsy.reclaim.remaining"])

	calls := s.reclaimCalls()
	_, err = s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrNotDue)
	s.Equal(calls, s.reclaimCalls(), "no provider call before the backoff ends")
	s.Equal(1, s.load(cur.ID).Attempts)

	s.now = Due(s.load(cur.ID)).Add(-time.Millisecond)
	_, err = s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrNotDue)
	s.now = Due(s.load(cur.ID))
	got, err = s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Equal(2, got.Attempts)
	s.Equal(2*time.Second, Backoff(got.Attempts))
}

func (s *EngineSuite) TestTheAttemptIsStoredBeforeTheProviderIsCalled() {
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	stored := -1
	s.fake.SetHook(func(_ context.Context, c providertest.Call) {
		if c.Method == providertest.MethodReclaim {
			stored = s.load(cur.ID).Attempts
		}
	})
	s.now = cur.Updated
	_, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().NoError(err)
	s.Equal(1, stored)
}

func (s *EngineSuite) TestTheFifthFailureOrphansAndRetriesContinue() {
	s.Equal(orphanAfter, MaxFailures)
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	s.fake.SetError(providertest.MethodReclaim, errBoom)
	s.now = cur.Updated
	for attempt := 1; attempt <= orphanAfter; attempt++ {
		eng := s.build(s.store)
		got, err := eng.Reclaim(context.Background(), cur.ID)
		s.Require().ErrorIs(err, ErrReclaimIncomplete)
		s.Equal(attempt, got.Attempts)
		wantState := session.StateReclaiming
		if attempt == orphanAfter {
			wantState = session.StateOrphaned
		}
		s.Equal(wantState, got.State, "attempt %d", attempt)
		s.now = Due(s.load(cur.ID))
	}
	last := s.events()[orphanAfter-1]
	s.Equal(true, last.Data["devsy.reclaim.orphaned"])
	s.Equal(false, s.events()[orphanAfter-2].Data["devsy.reclaim.orphaned"])

	got, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Equal(session.StateOrphaned, got.State)
	s.Equal(orphanAfter+1, got.Attempts)

	s.fake.SetError(providertest.MethodReclaim, nil)
	s.now = Due(s.load(cur.ID))
	got, err = s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, got.State)
	final := s.events()[len(s.events())-1]
	s.Equal("deleted", final.Data["devsy.reclaim.result"])
	s.Equal(true, final.Data["devsy.reclaim.orphaned"])
}

func (s *EngineSuite) TestAnAuditFailureDuringReclaimKeepsTheSessionReclaiming() {
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	s.spy.err = errBoom
	s.now = cur.Updated
	got, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrAuditFailed)
	s.Equal(session.StateReclaiming, got.State)
	s.Equal(session.StateReclaiming, s.load(cur.ID).State)
	s.Equal(1, s.load(cur.ID).Attempts)
	s.Empty(s.fake.Snapshot(), "the resources are already gone")

	s.spy.err = nil
	s.now = Due(s.load(cur.ID))
	got, err = s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, got.State)
	s.Equal(2, got.Attempts)
}

func (s *EngineSuite) TestAListingFailureIsAFailedAttempt() {
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	s.fake.SetError(providertest.MethodList, errBoom)
	s.now = cur.Updated
	got, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Equal(session.StateReclaiming, got.State)
	ev := s.events()[0]
	s.Equal("failed", ev.Data["devsy.reclaim.result"])
	s.NotContains(ev.Data, "devsy.reclaim.remaining")
}

func (s *EngineSuite) TestReclaimRefusesSessionsThatAreNotBeingReclaimed() {
	for _, state := range []session.State{
		session.StateQueued, session.StateReady, session.StateFailed, session.StateDeleted,
	} {
		cur := s.sessionIn(state)
		_, err := s.eng.Reclaim(context.Background(), cur.ID)
		s.Require().ErrorIs(err, ErrNotReclaimable, state)
		s.Equal(cur, s.load(cur.ID))
	}
	s.Empty(s.fake.Calls())
	s.Empty(s.events())
}

func (s *EngineSuite) TestACanceledContextRecordsNothing() {
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	s.now = cur.Updated
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := s.eng.Reclaim(ctx, cur.ID)
	s.Require().ErrorIs(err, context.Canceled)
	s.Equal(cur, s.load(cur.ID))

	ctx, cancel = context.WithCancel(context.Background())
	s.fake.SetHook(func(context.Context, providertest.Call) { cancel() })
	_, err = s.eng.Reclaim(ctx, cur.ID)
	s.Require().ErrorIs(err, context.Canceled)
	s.Equal(session.StateReclaiming, s.load(cur.ID).State)
	s.Equal(1, s.load(cur.ID).Attempts, "the attempt was stored before the call")
	s.Empty(s.events(), "an interrupted attempt writes no audit event")
}

func (s *EngineSuite) TestACanceledAttemptCountsTowardTheOrphanThreshold() {
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	s.fake.SetError(providertest.MethodReclaim, errBoom)
	s.now = cur.Updated
	fail := func() session.Session {
		got, err := s.eng.Reclaim(context.Background(), cur.ID)
		s.Require().ErrorIs(err, ErrReclaimIncomplete)
		s.now = Due(got)
		return got
	}
	fail()
	fail()

	ctx, cancel := context.WithCancel(context.Background())
	s.fake.SetHook(func(context.Context, providertest.Call) { cancel() })
	_, err := s.eng.Reclaim(ctx, cur.ID)
	s.Require().ErrorIs(err, context.Canceled)
	s.Equal(3, s.load(cur.ID).Attempts, "the canceled attempt was counted")
	s.Equal(session.StateReclaiming, s.load(cur.ID).State, "but it decides nothing")
	s.fake.SetHook(nil)
	s.now = Due(s.load(cur.ID))

	s.Equal(session.StateReclaiming, fail().State)
	got := fail()
	s.Equal(orphanAfter, got.Attempts)
	s.Equal(session.StateOrphaned, got.State, "four failures and one cancel orphan the session")
}

func (s *EngineSuite) TestWaitsFollowTheBackoffScheduleExactly() {
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	s.fake.SetError(providertest.MethodReclaim, errBoom)
	s.now = cur.Updated
	for attempt, wait := range []time.Duration{
		time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second,
	} {
		_, err := s.eng.Reclaim(context.Background(), cur.ID)
		s.Require().ErrorIs(err, ErrReclaimIncomplete, "attempt %d", attempt+1)
		stored := s.load(cur.ID)
		s.Require().Equal(attempt+1, stored.Attempts)

		s.now = stored.Updated.Add(wait - time.Nanosecond)
		_, err = s.eng.Reclaim(context.Background(), cur.ID)
		s.Require().ErrorIs(err, ErrNotDue, "attempt %d, just before %s", attempt+1, wait)
		s.now = stored.Updated.Add(wait)
	}
	got, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrReclaimIncomplete, "the 8s wait ends exactly at 8s")
	s.Equal(5, got.Attempts)
}

func (s *EngineSuite) TestReclaimRemovesOnlyTheExactSessionID() {
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	lookalikes := []string{cur.ID[:len(cur.ID)-1], cur.ID + "x", strings.ToUpper(cur.ID)}
	for i, label := range lookalikes {
		s.fake.Add(s.workspace(fmt.Sprintf("lookalike-%d", i), s.poolLabels(label)))
	}
	s.now = cur.Updated
	got, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, got.State)
	s.Len(s.fake.Snapshot(), len(lookalikes), "only the lookalikes stay")
	for _, ev := range s.events() {
		s.NotContains(ev.Data, "devsy.reclaim.remaining")
	}
}

func (s *EngineSuite) TestARetryAfterACrashKeepsTheFirstEnd() {
	cur := s.crashAfterEnd(session.StateBusy)
	got, err := s.eng.Fail(cur.ID, EndFailed)
	s.Require().NoError(err)
	s.assertSingleEnd(got, EndInterrupted)
}

func (s *EngineSuite) TestReconcileAfterACrashKeepsTheFirstEnd() {
	s.reconcileAfterCrash(session.StateBusy)
}

func (s *EngineSuite) TestReconcileAfterACrashFinishesAQueuedEnd() {
	s.reconcileAfterCrash(session.StateQueued)
}

func (s *EngineSuite) TestRecordEndFailureLeavesSessionUnchangedAndWritesNothing() {
	cur := s.sessionIn(session.StateReady)
	eng := s.build(failingEndStore{Store: s.store})
	_, err := eng.Fail(cur.ID, EndFailed)
	s.Require().ErrorIs(err, errBoom)
	s.Equal(cur, s.load(cur.ID))
	s.Empty(s.events())
}

func (s *EngineSuite) TestAnInvalidStoredEndReasonIsNotReused() {
	cur := s.sessionIn(session.StateReady)
	_, err := s.store.RecordEnd(cur.ID, "outside_enum")
	s.Require().NoError(err)
	_, err = s.eng.Fail(cur.ID, EndFailed)
	s.Require().ErrorIs(err, ErrInvalidEndReason)
	s.Empty(s.events())
}

func (s *EngineSuite) TestTwoEnginesOnOneStoreWriteOneEnd() {
	cur := s.sessionIn(session.StateBusy)
	entered := make(chan audit.Event, 2)
	release := make(chan struct{})
	defer close(release)
	rendezvous := auditFunc(func(ev audit.Event) error {
		entered <- ev
		<-release
		return s.spy.next.Write(ev)
	})
	other := s.build(s.store)
	s.eng.auditor, other.auditor = rendezvous, rendezvous
	results := make(chan error, 2)
	go func() {
		_, err := s.eng.Fail(cur.ID, EndFailed)
		results <- err
	}()
	go func() {
		_, err := other.Fail(cur.ID, EndInterrupted)
		results <- err
	}()
	first, second := waitForEndEvent(s.T(), entered), waitForEndEvent(s.T(), entered)
	release <- struct{}{}
	release <- struct{}{}
	one, two := <-results, <-results
	s.Require().True((one == nil) != (two == nil))
	s.Require().ErrorIs(errors.Join(one, two), session.ErrStateConflict)
	s.NotEmpty(first.ID)
	s.Equal(first, second)
	got := s.load(cur.ID)
	s.assertSingleEnd(got, EndReason(got.EndReason))
}

func waitForEndEvent(t *testing.T, events <-chan audit.Event) audit.Event {
	t.Helper()
	select {
	case event := <-events:
		return event
	case <-time.After(5 * time.Second):
		t.Fatal("engine did not reach the end audit")
		return audit.Event{}
	}
}

func (s *EngineSuite) TestConcurrentFailAndBeginReclaimWriteOneEnd() {
	cur := s.sessionIn(session.StateBusy)
	s.eng.auditor = s.spy.next
	failed := make(chan error, 1)
	go func() {
		_, err := s.eng.Fail(cur.ID, EndFailed)
		failed <- err
	}()
	_, err := s.eng.BeginReclaim(cur.ID, EndTTL)
	s.Require().NoError(err)
	if err := <-failed; err != nil {
		s.Require().ErrorIs(err, ErrNotEndable)
	}
	got := s.load(cur.ID)
	s.Equal(session.StateReclaiming, got.State)
	s.assertSingleEnd(got, EndReason(got.EndReason))
}

func (s *EngineSuite) TestAClockThatSteppedBackDoesNotStallReclaim() {
	cur := s.sessionIn(session.StateReclaiming)
	s.spawn(cur.ID)
	s.fake.SetError(providertest.MethodReclaim, errBoom)
	s.now = cur.Updated
	_, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.now = s.load(cur.ID).Updated.Add(-time.Hour)
	_, err = s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Equal(2, s.load(cur.ID).Attempts)
}

func (s *EngineSuite) TestAnEngineRefusesASessionFromAnotherPool() {
	cur := s.sessionIn(session.StateReady)
	reclaiming := s.sessionIn(session.StateReclaiming)
	s.spawn(reclaiming.ID)
	eng, err := New(Config{
		Pool: otherPool, Store: s.store, Audit: s.spy, Provider: s.fake,
		Now: func() time.Time { return s.now },
	})
	s.Require().NoError(err)
	_, err = eng.Fail(cur.ID, EndFailed)
	s.Require().ErrorIs(err, ErrForeignPool)
	_, err = eng.BeginReclaim(cur.ID, EndTTL)
	s.Require().ErrorIs(err, ErrForeignPool)
	s.now = reclaiming.Updated
	_, err = eng.Reclaim(context.Background(), reclaiming.ID)
	s.Require().ErrorIs(err, ErrForeignPool)
	s.Equal(cur, s.load(cur.ID))
	s.Equal(reclaiming, s.load(reclaiming.ID))
	s.Empty(s.events())
	s.Len(s.fake.Snapshot(), 2, "the pool's resources stay")
	s.Len(s.fake.Calls(), 1, "only the test's own spawn")
}

func (s *EngineSuite) TestAFailedSessionReclaimsWhateverReasonIsSupplied() {
	for _, reason := range []EndReason{"", "bogus", EndTTL} {
		cur := s.sessionIn(session.StateFailed)
		got, err := s.eng.BeginReclaim(cur.ID, reason)
		s.Require().NoError(err, reason)
		s.Equal("failed", got.Reason)
	}
	s.Empty(s.events())
}

func (s *EngineSuite) TestAnEndBeforeTheSessionWasCreatedReportsZeroDuration() {
	cur := s.sessionIn(session.StateReady)
	cur.EndReason, cur.EndedAt = string(EndFailed), cur.Created.Add(-time.Hour)
	s.Require().NoError(s.eng.writeEnd(cur))
	s.InDelta(0, s.events()[0].Data[attrkey.DurationMS], 0)
}

func (s *EngineSuite) TestRemainingKindsAreMappedDeduplicatedAndSorted() {
	cur := s.sessionIn(session.StateReclaiming)
	for _, r := range []provider.Resource{
		{Kind: "sidecar", Name: "z-side"},
		{Kind: "gizmo", Name: "unmapped"},
		{Kind: "workspace", Name: "w1"},
		{Kind: kindNetwork, Name: "n1"},
		{Kind: "workspace", Name: "w2"},
	} {
		r.Labels = s.poolLabels(cur.ID)
		s.fake.Add(r)
	}
	s.fake.SetError(providertest.MethodReclaim, errBoom)
	s.now = cur.Updated
	_, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Equal([]any{kindContainer, kindNetwork, "sidecar"},
		s.events()[0].Data["devsy.reclaim.remaining"])
}

func (s *EngineSuite) TestOnlyUnmappedKindsLeaveRemainingOut() {
	cur := s.sessionIn(session.StateReclaiming)
	s.fake.Add(provider.Resource{Kind: "gizmo", Name: "g", Labels: s.poolLabels(cur.ID)})
	s.fake.SetError(providertest.MethodReclaim, errBoom)
	s.now = cur.Updated
	_, err := s.eng.Reclaim(context.Background(), cur.ID)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	ev := s.events()[0]
	s.Equal("partial", ev.Data["devsy.reclaim.result"])
	s.NotContains(ev.Data, "devsy.reclaim.remaining")
}

func (s *EngineSuite) reconcileAfterCrash(state session.State) {
	s.T().Helper()
	cur := s.crashAfterEnd(state)
	_, err := s.eng.Reconcile(context.Background())
	s.Require().NoError(err)
	got := s.load(cur.ID)
	s.Equal(session.StateReclaiming, got.State)
	s.assertSingleEnd(got, EndInterrupted)
}

func (s *EngineSuite) crashAfterEnd(state session.State) session.Session {
	s.T().Helper()
	cur := s.sessionIn(state)
	crashing := s.build(failingStore{Store: s.store, err: errBoom})
	_, err := crashing.BeginReclaim(cur.ID, EndInterrupted)
	s.Require().ErrorIs(err, errBoom)
	s.Equal(state, s.load(cur.ID).State)
	s.Require().Len(s.events(), 1)
	s.eng.auditor = s.spy.next
	return cur
}

func (s *EngineSuite) assertSingleEnd(got session.Session, reason EndReason) {
	s.T().Helper()
	var ends []recordedEvent
	for _, ev := range s.events() {
		if ev.Type == envelope.AuditSessionEnd {
			ends = append(ends, ev)
		}
	}
	s.Require().Len(ends, 1)
	s.Equal(got.ID, ends[0].Session)
	s.Equal(string(reason), ends[0].Data[attrkey.SessionEndReason])
	s.Equal(string(reason), got.Reason)
	s.Equal(string(reason), got.EndReason)
}

func (s *EngineSuite) setupWithLimits(lim session.Limits) {
	layout, err := session.NewLayout(filepath.Join(s.T().TempDir(), "pools"), testPool)
	s.Require().NoError(err)
	lock, err := layout.Lock()
	s.Require().NoError(err)
	s.lock = lock
	s.T().Cleanup(func() { _ = lock.Release() })
	store, err := session.OpenStore(layout.SessionsDir(), testPool, lock, lim)
	s.Require().NoError(err)
	s.store = store
	s.sessionsDir = layout.SessionsDir()
	s.T().Cleanup(func() { _ = store.Close() })
	s.auditDir = filepath.Join(s.T().TempDir(), "audit")
	astore, err := audit.Open(s.auditDir)
	s.Require().NoError(err)
	writer, err := audit.NewWriter(astore, audit.WriterConfig{
		Pool: testPool, Host: "h_test", PolicyVersion: testVersion, ConfigVersion: testVersion,
	})
	s.Require().NoError(err)
	s.spy = &spyAuditor{next: writer, written: make(map[string]bool)}
	s.fake = new(providertest.Fake)
	s.now = time.Now()
	s.eng = s.build(s.store)
}

func (s *EngineSuite) poolLabels(id string) map[string]string {
	labels := map[string]string{provider.LabelPool: testPool}
	if id != "" {
		labels[provider.LabelSession] = id
	}
	return labels
}

func (s *EngineSuite) build(store Store) *Engine {
	eng, err := New(Config{
		Pool: testPool, Store: store, Audit: s.spy, Provider: s.fake,
		Now: func() time.Time { return s.now },
	})
	s.Require().NoError(err)
	return eng
}

func (s *EngineSuite) sessionIn(state session.State) session.Session {
	s.T().Helper()
	s.keys++
	adm, err := s.store.Admit(fmt.Sprintf("key-%d", s.keys))
	s.Require().NoError(err)
	cur := adm.Session
	if state == session.StateQueued {
		return cur
	}
	cur, ok, err := s.store.Promote()
	s.Require().NoError(err)
	s.Require().True(ok)
	for _, next := range setupPaths[state] {
		reason := ""
		switch next {
		case session.StateFailed:
			reason = string(EndFailed)
		case session.StateReclaiming:
			reason = string(EndTTL)
		}
		cur, err = s.store.Transition(cur.ID, cur.State, next, reason)
		s.Require().NoError(err)
	}
	return cur
}

func (s *EngineSuite) events() []recordedEvent {
	s.T().Helper()
	reader, err := audit.OpenReader(s.auditDir)
	s.Require().NoError(err)
	var out []recordedEvent
	err = reader.Scan(audit.ReaderFilter{}, func(line []byte) error {
		var ev recordedEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return err
		}
		out = append(out, ev)
		return nil
	}, nil)
	s.Require().NoError(err)
	return out
}

func (s *EngineSuite) load(id string) session.Session {
	s.T().Helper()
	got, err := s.store.Load(id)
	s.Require().NoError(err)
	return got
}

func (s *EngineSuite) spawn(id string) {
	s.T().Helper()
	spec := provider.Spec{Pool: testPool, Session: id, Image: "busybox"}
	s.Require().NoError(s.fake.Spawn(context.Background(), spec))
}

func (s *EngineSuite) reclaimCalls() int {
	n := 0
	for _, c := range s.fake.Calls() {
		if c.Method == providertest.MethodReclaim {
			n++
		}
	}
	return n
}
