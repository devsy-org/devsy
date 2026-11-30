//go:build !windows

package engine

import (
	"context"
	"errors"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/pkg/pool/audit"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/provider/providertest"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

const (
	runKey    = "run-key"
	runSocket = "/pool/events.sock"

	stepOpen     = "Open"
	stepClose    = "Close"
	stepJob      = "Job"
	stepReclaim  = "Reclaim"
	stepSpawn    = "Spawn"
	stepStart    = "Start"
	stepWait     = "Wait"
	sidecarImage = "sidecar"
	auditEnd     = "session.end"
	auditPolicy  = "policy.apply"
)

type runChannels struct {
	log     []string
	openID  string
	openErr error
	waitErr error
}

func (c *runChannels) Open(s session.Session) (SessionChannel, error) {
	c.log = append(c.log, stepOpen)
	if c.openErr != nil {
		return nil, c.openErr
	}
	c.openID = s.ID
	return c, nil
}

func (c *runChannels) Wait(_ context.Context, id string) error {
	c.log = append(c.log, stepWait)
	if c.openID != id {
		return provider.ErrEnforcerUnavailable
	}
	return c.waitErr
}

func (*runChannels) Socket() string { return runSocket }

func (c *runChannels) Close() error {
	c.log = append(c.log, stepClose)
	c.openID = ""
	return nil
}

type runProvider struct {
	*providertest.Fake
	wait     func(context.Context, string) error
	channels *runChannels
	spec     provider.Spec
	verdict  string
}

func (p *runProvider) Spawn(ctx context.Context, spec provider.Spec) error {
	p.channels.log = append(p.channels.log, stepSpawn)
	p.spec = spec
	return p.Fake.Spawn(ctx, spec)
}

func (p *runProvider) Start(
	ctx context.Context,
	pool, id string,
	opts provider.StartOptions,
) error {
	p.channels.log = append(p.channels.log, stepStart)
	if err := p.wait(ctx, id); err != nil {
		return err
	}
	p.SetStartPolicy(id, provider.PolicyVerdict{Result: p.verdict})
	return p.Fake.Start(ctx, pool, id, opts)
}

func (p *runProvider) Reclaim(ctx context.Context, pool, id string) error {
	p.channels.log = append(p.channels.log, stepReclaim)
	return p.Fake.Reclaim(ctx, pool, id)
}

type runAuditor struct {
	next      Auditor
	reject    string
	endWrites int
}

func (a *runAuditor) Write(ev audit.Event) error {
	if ev.Type == envelope.AuditSessionEnd {
		a.endWrites++
	}
	if a.reject == ev.Type || a.reject == "*" {
		return errBoom
	}
	return a.next.Write(ev)
}

type runFixture struct {
	eng      *Engine
	channels *runChannels
	provider *runProvider
	auditor  *runAuditor
}

func (s *EngineSuite) TestRunWithResultPersistsExitCode() {
	f := s.setupRun()
	code := 7
	adm, err := f.eng.RunWithResult(
		s.T().Context(),
		runKey,
		func(context.Context, string) (JobResult, error) {
			return JobResult{ExitCode: &code}, nil
		},
	)
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, adm.Session.State)
	got := s.load(adm.Session.ID)
	s.Equal(string(EndCompleted), got.EndReason)
	s.Require().NotNil(got.ExitCode)
	s.Equal(code, *got.ExitCode)
}

func (s *EngineSuite) TestRunWithResultRecordsJobTimeout() {
	f := s.setupRun()
	adm, err := f.eng.RunWithResult(
		s.T().Context(),
		runKey,
		func(context.Context, string) (JobResult, error) {
			return JobResult{TimedOut: true}, nil
		},
	)
	s.Require().NoError(err)
	got := s.load(adm.Session.ID)
	s.Equal(string(EndJobTimeout), got.EndReason)
	s.Nil(got.ExitCode)
}

func (s *EngineSuite) TestRunPromotesExistingQueuedAdmission() {
	f := s.setupRun()
	queued, err := s.store.Admit(runKey)
	s.Require().NoError(err)
	s.Require().Equal(session.StateQueued, queued.Session.State)
	jobs := 0
	adm, err := f.eng.Run(s.T().Context(), runKey, func(_ context.Context, id string) error {
		jobs++
		s.Equal(queued.Session.ID, id)
		s.Equal(session.StateBusy, s.load(id).State)
		return nil
	})
	s.Require().NoError(err)
	s.True(adm.Existing)
	s.Equal(queued.Session.ID, adm.Session.ID)
	s.Equal(session.StateDeleted, adm.Session.State)
	s.Equal(1, jobs)
	s.Equal(newRunOrders().started, f.channels.log)
}

func (s *EngineSuite) TestRunDoesNotReclaimWhenSessionCannotEnd() {
	f := s.setupRun()
	adm, err := f.eng.Run(s.T().Context(), runKey, func(_ context.Context, id string) error {
		_, err := f.eng.BeginReclaim(id, EndTTL)
		s.Require().NoError(err)
		return nil
	})
	s.Require().ErrorIs(err, ErrNotEndable)
	s.Equal(session.StateReclaiming, s.load(adm.Session.ID).State)
	s.NotEmpty(s.fake.Snapshot())
	s.Equal([]string{stepOpen, stepSpawn, stepStart, stepWait}, f.channels.log)
	s.Equal(adm.Session.ID, f.channels.openID)
	s.Equal(1, f.auditor.endWrites)
}

const runPanicCanary = "private panic value"

func (s *EngineSuite) TestRunAdmissionObserverPanic() {
	f := s.setupRun()
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	adm, err := f.eng.RunObserved(ctx, runKey, unexpectedRunJob, func(session.Admission, bool) {
		cancel()
		panic(runPanicCanary)
	})
	s.checkRunPanicFailure(adm, err)
}

func (s *EngineSuite) TestRunStorePanicBeforeOutcome() {
	f := s.setupRun()
	f.eng.store = &panickingRunStore{Store: f.eng.store}
	adm, err := f.eng.RunWithResult(s.T().Context(), runKey, unexpectedRunJob)
	s.checkRunPanicFailure(adm, err)
}

func (s *EngineSuite) checkRunPanicFailure(adm session.Admission, err error) {
	s.T().Helper()
	s.Require().ErrorIs(err, ErrRunPanic)
	s.NotContains(err.Error(), runPanicCanary)
	cur := s.load(adm.Session.ID)
	s.Equal(string(EndFailed), cur.EndReason)
	s.Equal(session.StateDeleted, cur.State)
	s.Equal(1, cur.Attempts)
}

type panickingRunStore struct{ Store }

func (panickingRunStore) Promote() (session.Session, bool, error) {
	panic(runPanicCanary)
}

func unexpectedRunJob(context.Context, string) (JobResult, error) {
	return JobResult{}, errors.New("job must not run")
}

func completedRunJob(context.Context, string) (JobResult, error) {
	code := 7
	return JobResult{ExitCode: &code}, nil
}

type panickingEndTransition struct {
	Store
	panicked bool
}

func (s *panickingEndTransition) Transition(
	id string, from, to session.State, reason string,
) (session.Session, error) {
	if to == session.StateReclaiming && !s.panicked {
		s.panicked = true
		panic(runPanicCanary)
	}
	return s.Store.Transition(id, from, to, reason)
}

func (s *EngineSuite) TestRunEndTransitionPanicPreservesOutcome() {
	f := s.setupRun()
	f.eng.store = &panickingEndTransition{Store: f.eng.store}
	adm, err := f.eng.RunWithResult(s.T().Context(), runKey, completedRunJob)
	s.Require().ErrorIs(err, ErrRunPanic)
	s.NotContains(err.Error(), runPanicCanary)
	s.Equal(session.StateDeleted, adm.Session.State)
	s.checkCompletedReplay(f, adm.Session.ID)
}

func (s *EngineSuite) TestRunEndObserverPanicPreservesOutcome() {
	f := s.setupRun()
	observed := false
	adm, err := f.eng.RunObserved(s.T().Context(), runKey, completedRunJob,
		func(adm session.Admission, _ bool) {
			if adm.Session.State == session.StateReclaiming {
				observed = true
				panic(runPanicCanary)
			}
		})
	s.Require().NoError(err)
	s.True(observed)
	s.Equal(session.StateDeleted, adm.Session.State)
	s.checkCompletedReplay(f, adm.Session.ID)
}

func (s *EngineSuite) TestRunReclaimPanicPreservesOutcome() {
	f := s.setupRun()
	f.provider.SetHook(func(_ context.Context, call providertest.Call) {
		if call.Method == providertest.MethodReclaim {
			panic(runPanicCanary)
		}
	})
	adm, err := f.eng.RunWithResult(s.T().Context(), runKey, completedRunJob)
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.ErrorIs(err, ErrRunPanic)
	s.NotContains(err.Error(), runPanicCanary)
	s.Equal(session.StateReclaiming, adm.Session.State)
	s.Equal(1, adm.Session.Attempts)
	s.checkCompletedReplay(f, adm.Session.ID)
	s.checkReclaimFailureAudit(adm.Session.ID)
	f.provider.SetHook(nil)
	s.now = Due(adm.Session)
	next, err := f.eng.Reclaim(s.T().Context(), adm.Session.ID)
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, next.State)
}

type failingReclaimBookkeeping struct {
	Store
	failCount bool
}

func (s failingReclaimBookkeeping) CountReclaimAttempt(id string) (session.Session, error) {
	if s.failCount {
		return session.Session{}, errBoom
	}
	return s.Store.CountReclaimAttempt(id)
}

func (s failingReclaimBookkeeping) Transition(
	id string, from, to session.State, reason string,
) (session.Session, error) {
	if to == session.StateDeleted {
		return session.Session{}, errBoom
	}
	return s.Store.Transition(id, from, to, reason)
}

func (s *EngineSuite) TestRunReclaimBookkeepingErrorPreservesOutcome() {
	for name, failCount := range map[string]bool{"count attempt": true, "settle state": false} {
		s.Run(name, func() {
			s.SetupTest()
			f := s.setupRun()
			f.eng.store = failingReclaimBookkeeping{Store: f.eng.store, failCount: failCount}
			adm, err := f.eng.RunWithResult(s.T().Context(), runKey, completedRunJob)
			s.Require().ErrorIs(err, errBoom)
			s.Equal(session.StateReclaiming, adm.Session.State)
			s.Equal(string(EndCompleted), adm.Session.EndReason)
			s.Equal(7, ReplayExitCode(adm.Session))
			s.checkCompletedReplay(f, adm.Session.ID)
		})
	}
}

func (s *EngineSuite) checkReclaimFailureAudit(id string) {
	s.T().Helper()
	for _, ev := range s.events() {
		if ev.Session == id && ev.Type == eventReclaim {
			s.Equal(resultFailed, ev.Data[attrkey.ReclaimResult])
			return
		}
	}
	s.Fail("missing reclaim failure audit")
}

func (s *EngineSuite) checkCompletedReplay(f runFixture, id string) {
	s.T().Helper()
	replay, err := f.eng.RunWithResult(s.T().Context(), runKey, unexpectedRunJob)
	s.Require().NoError(err)
	s.True(replay.Existing)
	s.Equal(id, replay.Session.ID)
	s.Equal(string(EndCompleted), replay.Session.EndReason)
	s.Equal(7, ReplayExitCode(replay.Session))
	var endReasons []string
	for _, ev := range s.events() {
		if ev.Session == id && ev.Type == envelope.AuditSessionEnd {
			endReasons = append(endReasons, ev.Data[attrkey.SessionEndReason].(string))
		}
	}
	s.Equal([]string{string(EndCompleted)}, endReasons)
}

func (s *EngineSuite) setupRun() runFixture {
	ch := new(runChannels)
	p := &runProvider{Fake: s.fake, wait: ch.Wait, channels: ch}
	a := &runAuditor{next: s.spy.next}
	e, err := New(Config{
		Pool: testPool, Store: s.store, Audit: a, Provider: p,
		Now: func() time.Time { return s.now }, Channels: ch,
		SpawnSpec: func(session.Session) provider.Spec {
			return provider.Spec{
				Image:  testVersion,
				Egress: &provider.EgressSpec{Image: sidecarImage},
			}
		},
	})
	s.Require().NoError(err)
	return runFixture{eng: e, channels: ch, provider: p, auditor: a}
}

type runCase struct {
	name       string
	configure  func(runFixture)
	jobErr     error
	cancelJob  bool
	cancelAt   providertest.Method
	wantErr    error
	reason     EndReason
	pendingEnd EndReason
	order      []string
	audit      []string
	finalState session.State
}

func (s *EngineSuite) TestRunEndPaths() {
	for _, tc := range runEndCases() {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.checkRunCase(tc)
		})
	}
}

type runOrders struct{ withJob, started, end, withPolicy, ready []string }

func newRunOrders() runOrders {
	end := []string{auditEnd, eventReclaim}
	return runOrders{
		withJob: []string{
			stepOpen,
			stepSpawn,
			stepStart,
			stepWait,
			stepJob,
			stepReclaim,
			stepClose,
		},
		started:    []string{stepOpen, stepSpawn, stepStart, stepWait, stepReclaim, stepClose},
		end:        end,
		withPolicy: append([]string{auditPolicy}, end...),
		ready:      append([]string{auditPolicy, envelope.AuditSessionReady}, end...),
	}
}

func runEndCases() []runCase {
	o := newRunOrders()
	return slices.Concat(runJobCases(o), runStartCases(o), runAuditCases(o), runCancelCases(o))
}

func runCancelCases(o runOrders) []runCase {
	return []runCase{
		{
			name: "cancel during spawn", cancelAt: providertest.MethodSpawn,
			wantErr: context.Canceled, reason: EndInterrupted,
			order: []string{stepOpen, stepSpawn, stepReclaim, stepClose}, audit: o.end,
		},
		{
			name: "cancel during start", cancelAt: providertest.MethodStart,
			wantErr: context.Canceled, reason: EndInterrupted, order: o.started, audit: o.end,
		},
	}
}

func runJobCases(o runOrders) []runCase {
	return []runCase{
		{name: "success", reason: EndCompleted, order: o.withJob, audit: o.ready},
		{
			name:    "job error",
			jobErr:  errBoom,
			wantErr: errBoom,
			reason:  EndFailed,
			order:   o.withJob,
			audit:   o.ready,
		},
		{
			name:      "caller cancels",
			cancelJob: true,
			wantErr:   context.Canceled,
			reason:    EndInterrupted,
			order:     o.withJob,
			audit:     o.ready,
		},
	}
}

func runStartCases(o runOrders) []runCase {
	return []runCase{
		{
			name:      "channel open fails",
			configure: func(f runFixture) { f.channels.openErr = errBoom },
			wantErr:   errBoom,
			reason:    EndFailed,
			order:     []string{stepOpen, stepReclaim},
			audit:     o.end,
		},
		{name: "partial spawn fails", configure: func(f runFixture) {
			f.provider.FailNextSpawnAfterWorkspace(errBoom)
		}, wantErr: errBoom, reason: EndFailed, order: []string{stepOpen, stepSpawn, stepReclaim, stepClose}, audit: o.end},
		{
			name: "enforcer unavailable", configure: func(f runFixture) {
				f.channels.waitErr = provider.ErrEnforcerUnavailable
			}, wantErr: provider.ErrEnforcerUnavailable, reason: EndFailed,
			order: o.started, audit: o.end,
		},
		{
			name:      "policy refuses start",
			configure: func(f runFixture) { f.provider.verdict = provider.PolicyFailed },
			wantErr:   provider.ErrPolicyFailed,
			reason:    EndFailed,
			order:     o.started,
			audit:     o.withPolicy,
		},
	}
}

func runAuditCases(o runOrders) []runCase {
	return []runCase{
		{
			name:      "policy audit fails",
			configure: func(f runFixture) { f.auditor.reject = envelope.AuditPolicyApply },
			wantErr:   ErrAuditFailed,
			reason:    EndFailed,
			order:     o.started,
			audit:     o.end,
		},
		{
			name:      "o.ready audit fails",
			configure: func(f runFixture) { f.auditor.reject = envelope.AuditSessionReady },
			wantErr:   ErrAuditFailed,
			reason:    EndFailed,
			order:     o.started,
			audit:     o.withPolicy,
		},
		{
			name: "audit unavailable", configure: func(f runFixture) { f.auditor.reject = "*" },
			wantErr: ErrAuditFailed, order: o.started, finalState: session.StateSpawning,
			pendingEnd: EndFailed,
		},
		{
			name:       "o.end audit fails",
			configure:  func(f runFixture) { f.auditor.reject = envelope.AuditSessionEnd },
			wantErr:    ErrAuditFailed,
			order:      o.withJob,
			audit:      o.ready[:2],
			finalState: session.StateBusy,
			pendingEnd: EndCompleted,
		},
		{
			name:       "reclaim audit fails",
			configure:  func(f runFixture) { f.auditor.reject = envelope.AuditSessionReclaim },
			wantErr:    ErrAuditFailed,
			reason:     EndCompleted,
			order:      o.withJob,
			audit:      o.ready[:3],
			finalState: session.StateReclaiming,
		},
	}
}

func (s *EngineSuite) checkRunCase(tc runCase) {
	f := s.setupRun()
	if tc.configure != nil {
		tc.configure(f)
	}
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	f.provider.SetHook(func(_ context.Context, call providertest.Call) {
		if call.Method == tc.cancelAt {
			cancel()
		}
	})
	adm, err := f.eng.Run(ctx, runKey, func(jobCtx context.Context, id string) error {
		f.channels.log = append(f.channels.log, stepJob)
		s.Equal(ctx, jobCtx)
		s.Equal(session.StateBusy, s.load(id).State)
		s.True(s.fake.Started(testPool, id))
		s.now = s.load(id).Created.Add(2 * time.Second)
		if tc.cancelJob {
			cancel()
		}
		return tc.jobErr
	})
	if tc.wantErr == nil {
		s.Require().NoError(err)
	} else {
		s.Require().ErrorIs(err, tc.wantErr)
	}
	s.Equal(tc.order, f.channels.log)
	s.Empty(f.channels.openID)
	s.Empty(f.eng.openChannels)
	s.Empty(s.fake.Snapshot())
	cur := s.load(adm.Session.ID)
	if tc.finalState == "" {
		tc.finalState = session.StateDeleted
	}
	s.Equal(tc.finalState, cur.State)
	s.Equal(string(tc.reason), cur.Reason)
	s.checkRunAdmission(cur, adm.Session, tc.pendingEnd)
	s.checkRunAudit(cur.ID, tc)
	s.Equal(1, f.auditor.endWrites, "session.end was attempted once")
	if slices.Contains(tc.order, stepSpawn) {
		s.Equal(cur.ID, f.provider.spec.Session)
		s.Require().NotNil(f.provider.spec.Egress)
		s.Equal(runSocket, f.provider.spec.Egress.EventsSocket)
	}
}

func (s *EngineSuite) checkRunAudit(id string, tc runCase) {
	evs := s.events()
	s.Require().Len(evs, len(tc.audit))
	for i, ev := range evs {
		s.Equal(tc.audit[i], ev.Type)
		switch ev.Type {
		case envelope.AuditPolicyApply:
			s.Empty(ev.Session)
		case envelope.AuditSessionReady:
			s.Equal(id, ev.Session)
			s.Equal(testVersion, ev.Data[attrkey.ContainerImageID])
		case envelope.AuditSessionEnd:
			s.Equal(id, ev.Session)
			s.Equal(string(tc.reason), ev.Data[attrkey.SessionEndReason])
		}
	}
}

func (s *EngineSuite) TestRunReclaimRetryDoesNotWriteAnotherEnd() {
	f := s.setupRun()
	ctx := s.T().Context()
	s.fake.FailNext(providertest.MethodReclaim, errBoom)
	adm, err := f.eng.Run(ctx, runKey, func(context.Context, string) error { return nil })
	s.Require().ErrorIs(err, ErrReclaimIncomplete)
	s.Equal(session.StateReclaiming, adm.Session.State)
	s.Equal(1, f.auditor.endWrites)
	s.NotEmpty(s.fake.Snapshot())
	s.Equal([]string{stepOpen, stepSpawn, stepStart, stepWait, stepReclaim}, f.channels.log)
	s.Equal(adm.Session.ID, f.channels.openID)
	s.now = Due(adm.Session)
	got, err := f.eng.Reclaim(ctx, adm.Session.ID)
	s.Require().NoError(err)
	s.Equal(session.StateDeleted, got.State)
	s.Equal(2, got.Attempts)
	s.Equal(1, f.auditor.endWrites)
	s.Equal(
		[]string{stepOpen, stepSpawn, stepStart, stepWait, stepReclaim, stepReclaim, stepClose},
		f.channels.log,
	)
	s.Empty(f.eng.openChannels)
	s.Empty(s.fake.Snapshot())
	s.checkRunAudit(got.ID, runCase{
		reason: EndCompleted,
		audit: []string{
			auditPolicy,
			envelope.AuditSessionReady,
			auditEnd,
			eventReclaim,
			eventReclaim,
		},
	})
}

func (s *EngineSuite) TestRunRepeatReturnsExistingSession() {
	f := s.setupRun()
	ctx := s.T().Context()
	jobs := 0
	job := func(context.Context, string) error { jobs++; return nil }
	first, err := f.eng.Run(ctx, runKey, job)
	s.Require().NoError(err)
	repeat, err := f.eng.Run(ctx, runKey, job)
	s.Require().NoError(err)
	s.False(first.Existing)
	s.True(repeat.Existing)
	s.Equal(first.Session, repeat.Session)
	s.Equal(1, jobs)
	s.Equal(
		[]string{stepOpen, stepSpawn, stepStart, stepWait, stepReclaim, stepClose},
		f.channels.log,
	)
}

func (s *EngineSuite) TestRunDoesNotPromoteAnOlderAdmission() {
	f := s.setupRun()
	older := s.sessionIn(session.StateQueued)
	adm, err := f.eng.Run(s.T().Context(), runKey, func(context.Context, string) error {
		return errors.New("job must not run")
	})
	s.Require().ErrorIs(err, session.ErrPoolFull)
	s.Equal(older, s.load(older.ID))
	s.Equal(session.StateDeleted, adm.Session.State)
	s.Equal([]string{stepReclaim}, f.channels.log)
}

func (s *EngineSuite) TestStartRunEndsFailedPromotionBeforeReturning() {
	f := s.setupRun()
	older := s.sessionIn(session.StateQueued)
	ctx := s.T().Context()
	start, err := f.eng.startRun(ctx, runKey, runOptions{spec: f.eng.spawnSpec})
	s.Require().ErrorIs(err, session.ErrPoolFull)
	s.False(start.shouldEnd)
	ended := s.load(start.admission.Session.ID)
	s.Equal(session.StateDeleted, ended.State)
	s.Equal(ended, start.admission.Session)
	_, err = f.eng.BeginReclaim(older.ID, EndCompleted)
	s.Require().NoError(err)
	repeat, err := f.eng.startRun(ctx, runKey, runOptions{spec: f.eng.spawnSpec})
	s.Require().NoError(err)
	s.True(repeat.admission.Existing)
	s.Equal(ended, repeat.admission.Session)
	s.False(repeat.shouldEnd)
	s.Equal([]string{stepReclaim}, f.channels.log)
}

func (s *EngineSuite) TestRunCanceledBeforePromotionEndsFreshAdmission() {
	f := s.setupRun()
	adm := s.runCanceledBeforePromotion(f)
	s.False(adm.Existing)
}

func (s *EngineSuite) TestRunCanceledBeforePromotionEndsExistingAdmission() {
	parent := s.T()
	synctest.Test(parent, func(t *testing.T) {
		s.SetT(t)
		defer s.SetT(parent)
		s.checkCanceledExistingAdmission()
	})
}

func (s *EngineSuite) checkCanceledExistingAdmission() {
	f := s.setupRun()
	queued, err := s.store.Admit(runKey)
	s.Require().NoError(err)
	s.Require().Equal(session.StateQueued, queued.Session.State)

	canceled := s.runCanceledBeforePromotion(f)
	s.True(canceled.Existing)
	s.Equal(queued.Session.ID, canceled.Session.ID)

	// Advance the fake clock past the deleted admission's retention period.
	time.Sleep(session.KeyRetention)
	var jobID string
	next, err := f.eng.Run(s.T().Context(), runKey, func(_ context.Context, id string) error {
		jobID = id
		return nil
	})
	s.Require().NoError(err)
	s.False(next.Existing)
	s.NotEqual(canceled.Session.ID, next.Session.ID)
	s.Equal(next.Session.ID, jobID)
	s.Equal(session.StateDeleted, next.Session.State)
	s.Equal(string(EndCompleted), next.Session.Reason)
	s.Empty(f.provider.Snapshot())
}

func (s *EngineSuite) runCanceledBeforePromotion(f runFixture) session.Admission {
	s.T().Helper()
	// The provider wrapper logs reclaim alongside channel calls.
	f.eng.provider = f.provider.Fake
	defer func() { f.eng.provider = f.provider }()
	ctx, cancel := context.WithCancel(s.T().Context())
	cancel()
	jobCalled := false
	adm, err := f.eng.Run(ctx, runKey, func(context.Context, string) error {
		jobCalled = true
		return nil
	})
	s.Require().ErrorIs(err, context.Canceled)
	s.False(jobCalled)
	s.Empty(f.channels.log)
	s.Empty(f.eng.openChannels)
	s.False(slices.ContainsFunc(f.provider.Calls(), func(call providertest.Call) bool {
		return call.Method == providertest.MethodSpawn || call.Method == providertest.MethodStart
	}))
	s.Empty(f.provider.Snapshot())
	cur := s.load(adm.Session.ID)
	s.Equal(adm.Session, cur)
	s.Equal(session.StateDeleted, cur.State)
	s.False(cur.Started, "the queued session must never be promoted")
	s.Equal(string(EndInterrupted), cur.Reason)
	s.Equal(1, f.auditor.endWrites)
	s.checkRunAudit(cur.ID, runCase{reason: EndInterrupted, audit: newRunOrders().end})
	return adm
}

func (s *EngineSuite) checkRunAdmission(stored, returned session.Session, pending EndReason) {
	s.T().Helper()
	if pending != "" {
		s.Equal(string(pending), stored.EndReason)
		s.False(stored.EndedAt.IsZero())
		stored.EndReason, stored.EndedAt = "", time.Time{}
	}
	s.Equal(stored, returned)
}
