package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"math"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/signals/attrkey"
	"github.com/devsy-org/devsy/signals/envelope"
)

// ErrSpawnTimeout reports that the workspace did not start before its deadline.
var ErrSpawnTimeout = errors.New("workspace start deadline exceeded")

// ErrRunPanic reports a run failure without exposing the panic value.
var ErrRunPanic = errors.New("pool run panicked")

const cleanupTimeout = 30 * time.Second

// ChannelOpener opens the leased session event channel. Wire Wait into the
// provider's WithEgressReadiness option before passing it to New.
type ChannelOpener interface {
	Open(session.Session) (SessionChannel, error)
	Wait(context.Context, string) error
}

// SessionChannel is the open event channel for one session.
type SessionChannel interface {
	Socket() string
	Close() error
}

// Run starts an enforced session and runs job after the ready event is
// committed. Run promotes a queued admission even if it is Existing. It
// returns other Existing admissions without running the job; callers must
// inspect Session.State, which can include failed or deleted.
// When a queued admission cannot be promoted immediately, Run ends it and
// returns session.ErrPoolFull.
// The engine keeps the event channel open until the provider confirms the
// session's resources are gone, even if Run returns first.
// Run uses Config.SpawnSpec without preparation. Production callers must
// use RunWithSpec with a specbuild.Built.
func (e *Engine) Run(
	ctx context.Context, key string, job func(context.Context, string) error,
) (session.Admission, error) {
	return e.RunWithResult(ctx, key, resultJob(job))
}

// resultJob adapts a job without a result. A nil job stays nil so the run
// refuses it before admission.
func resultJob(
	job func(context.Context, string) error,
) func(context.Context, string) (JobResult, error) {
	if job == nil {
		return nil
	}
	return func(ctx context.Context, id string) (JobResult, error) {
		return JobResult{}, job(ctx, id)
	}
}

// JobResult is the exit status of an executed job.
type JobResult struct {
	ExitCode *int
	TimedOut bool
}

// RunWithResult is Run with a job result that is recorded at session end.
func (e *Engine) RunWithResult(
	ctx context.Context, key string, job func(context.Context, string) (JobResult, error),
) (session.Admission, error) {
	return e.RunObserved(ctx, key, job, nil)
}

// RunObserver receives admissions and committed transitions under the engine lock.
// It must not block or call back into the engine.
type RunObserver func(cur session.Admission, accepted bool)

func (o RunObserver) emit(adm session.Admission, accepted bool) {
	if o != nil {
		o(adm, accepted)
	}
}

func (o RunObserver) state(cur session.Session) {
	o.emit(session.Admission{Session: cur}, false)
}

// RunObserved is RunWithResult with optional progress notifications. It uses
// Config.SpawnSpec without preparation.
func (e *Engine) RunObserved(
	ctx context.Context, key string, job func(context.Context, string) (JobResult, error),
	observe RunObserver,
) (session.Admission, error) {
	return e.runObserved(ctx, key, job, runOptions{observe: observe, spec: e.spawnSpec})
}

type runOptions struct {
	observe RunObserver
	spec    spawnSpec
}

func (e *Engine) runObserved(
	ctx context.Context, key string, job func(context.Context, string) (JobResult, error),
	opts runOptions,
) (session.Admission, error) {
	if e.channels == nil || opts.spec == nil || job == nil {
		return session.Admission{}, errors.New(
			"run requires channels, a spawn spec builder and a job",
		)
	}
	start, runErr := e.startRun(ctx, key, opts)
	defer start.releaseContext()
	adm := start.admission
	observe := opts.observe
	if !start.shouldEnd {
		return adm, runErr
	}
	ctx = start.ctx
	var result JobResult
	if runErr == nil && ctx.Err() == nil {
		result, runErr = callRunJob(ctx, adm.Session.ID, job)
	}
	end, runErr := runResult(ctx, result, runErr)
	cur, endErr := e.endSession(
		ctx, adm.Session, end, observerAfter(runErr, observe),
	)
	if cur.ID != "" {
		adm.Session = cur
	}
	return adm, errors.Join(runErr, endErr)
}

// observerAfter drops the observer once a job panicked, so no later
// transition reaches a caller whose job state is unknown.
func observerAfter(runErr error, observe RunObserver) RunObserver {
	if errors.Is(runErr, ErrRunPanic) {
		return nil
	}
	return observe
}

func callRunJob(
	ctx context.Context, id string, job func(context.Context, string) (JobResult, error),
) (_ JobResult, err error) {
	defer recoverRunPanic(&err)
	return job(ctx, id)
}

func recoverRunPanic(err *error) {
	if recover() != nil {
		*err = ErrRunPanic
	}
}

func runResult(ctx context.Context, result JobResult, err error) (session.EndResult, error) {
	if err == nil && result.TimedOut {
		return session.EndResult{Reason: string(EndJobTimeout)}, nil
	}
	if err == nil && result.ExitCode != nil && errors.Is(context.Cause(ctx), errSessionTTL) {
		return session.EndResult{Reason: string(EndCompleted), ExitCode: result.ExitCode}, nil
	}
	reason, err := runOutcome(ctx, err)
	end := session.EndResult{Reason: string(reason)}
	if reason == EndCompleted {
		end.ExitCode = result.ExitCode
	}
	return end, err
}

func runOutcome(ctx context.Context, err error) (EndReason, error) {
	if errors.Is(err, ErrSpawnTimeout) || errors.Is(err, ErrRunPanic) {
		return EndFailed, err
	}
	if errors.Is(context.Cause(ctx), errSessionTTL) {
		return EndTTL, errors.Join(err, errSessionTTL)
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return EndInterrupted, errors.Join(err, ctxErr)
	}
	if err != nil {
		return EndFailed, err
	}
	return EndCompleted, nil
}

type runStart struct {
	admission session.Admission
	shouldEnd bool
	ctx       context.Context
	cancel    context.CancelFunc
}

func (s runStart) releaseContext() {
	if s.cancel != nil {
		s.cancel()
	}
}

func (e *Engine) startRun(ctx context.Context, key string, opts runOptions) (runStart, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return runStart{}, err
	}
	if e.isStopping() {
		return runStart{}, ErrShuttingDown
	}
	return e.startRunLocked(ctx, key, opts)
}

func (e *Engine) startRunLocked(
	ctx context.Context, key string, opts runOptions,
) (start runStart, err error) {
	defer recoverRunPanic(&err)
	observe := opts.observe
	keyHash := sha256.Sum256([]byte(key))
	if err := e.discardRemovedBeforeAdmit(keyHash); err != nil {
		return runStart{}, err
	}
	adm, err := e.admit(ctx, key)
	if err != nil {
		return runStart{}, err
	}
	if adm.Session.Pool != e.pool {
		return runStart{}, ErrForeignPool
	}
	start.admission = adm
	if !e.claimRun(adm) {
		notifyRunObserver(observe, adm, true)
		return start, nil
	}
	start.shouldEnd = true
	start.ctx = ctx
	observe.emit(adm, true)
	if err := ctx.Err(); err != nil {
		return e.endUnpromotedRun(ctx, start, err)
	}
	cur, err := e.awaitSlot(ctx, adm.Session)
	if err != nil {
		return e.endUnpromotedRun(ctx, start, err)
	}
	start.admission.Session = cur
	start.ctx, start.cancel = e.runContext(ctx)
	ctx = start.ctx
	observe.state(cur)
	ch, err := e.channels.Open(cur)
	if err != nil {
		return start, err
	}
	e.openChannels[cur.ID] = ch
	defer e.bindExpiryKey(cur.ID, keyHash)
	start.admission.Session, err = e.startWorkspaceWithin(ctx, cur, ch, opts)
	return start, err
}

func (e *Engine) admit(ctx context.Context, key string) (session.Admission, error) {
	adm, err := e.store.Admit(key)
	for errors.Is(err, session.ErrPoolFull) && e.waitForRemoval(ctx) {
		adm, err = e.store.Admit(key)
	}
	if !e.waitForSlot || !errors.Is(err, session.ErrPoolFull) {
		return adm, err
	}
	if err := e.endAbandoned(ctx, math.MaxUint64); err != nil {
		return session.Admission{}, err
	}
	return e.store.Admit(key)
}

func (e *Engine) claimRun(adm session.Admission) bool {
	if adm.Existing && (adm.Session.State != session.StateQueued || e.runOwners[adm.Session.ID]) {
		return false
	}
	e.runOwners[adm.Session.ID] = true
	return true
}

func (e *Engine) endUnpromotedRun(
	ctx context.Context, start runStart, cause error,
) (runStart, error) {
	end, runErr := runResult(ctx, JobResult{}, cause)
	cur, endErr := e.endRunLocked(ctx, start.admission.Session.ID, end, nil)
	if cur.ID != "" {
		start.admission.Session = cur
	}
	start.shouldEnd = false
	delete(e.runOwners, start.admission.Session.ID)
	return start, errors.Join(runErr, endErr)
}

const slotPoll = 100 * time.Millisecond

// awaitSlot is called with e.mu held and releases it while it waits.
func (e *Engine) awaitSlot(ctx context.Context, admitted session.Session) (session.Session, error) {
	for {
		cur, err := e.tryPromote(ctx, admitted)
		if !e.waitForSlot || !errors.Is(err, session.ErrPoolFull) {
			return cur, err
		}
		e.mu.Unlock()
		select {
		case <-ctx.Done():
		case <-time.After(slotPoll):
		}
		e.mu.Lock()
		if err := ctx.Err(); err != nil {
			return session.Session{}, err
		}
		if e.isStopping() {
			return session.Session{}, ErrShuttingDown
		}
	}
}

func (e *Engine) tryPromote(
	ctx context.Context, admitted session.Session,
) (session.Session, error) {
	if e.waitForSlot {
		if err := e.endAbandoned(ctx, admitted.Seq); err != nil {
			return session.Session{}, err
		}
	}
	return e.promoteRun(admitted)
}

func (e *Engine) abandoned(s session.Session) bool {
	return s.State == session.StateQueued && s.EndReason == "" && !e.runOwners[s.ID]
}

func (e *Engine) endAbandoned(ctx context.Context, beforeSeq uint64) error {
	all, err := e.store.List()
	if err != nil {
		return err
	}
	for _, s := range all {
		if s.Seq >= beforeSeq || !e.abandoned(s) {
			continue
		}
		end := session.EndResult{Reason: string(EndPoolRestart)}
		if _, err := e.endRunLocked(ctx, s.ID, end, nil); err != nil {
			return err
		}
	}
	return nil
}

func (e *Engine) promoteRun(admitted session.Session) (session.Session, error) {
	if err := e.requireFirstInQueue(admitted); err != nil {
		return session.Session{}, err
	}
	if e.runtimeFull() {
		return session.Session{}, session.ErrPoolFull
	}
	cur, ok, err := e.store.Promote()
	if err != nil {
		return session.Session{}, err
	}
	if !ok {
		return session.Session{}, session.ErrPoolFull
	}
	if cur.ID != admitted.ID || cur.Pool != admitted.Pool {
		return session.Session{}, session.ErrStateConflict
	}
	return cur, nil
}

func (e *Engine) requireFirstInQueue(admitted session.Session) error {
	all, err := e.store.List()
	if err != nil {
		return err
	}
	if len(e.expiries) >= e.runtimeLimit {
		e.discardMissingExpiries(all, nil)
	}
	for _, s := range all {
		if s.State == session.StateDeleted && e.expiryUnclaimed(s.ID) {
			e.forgetDeletedExpiry(s)
		}
		if s.State == session.StateQueued && s.Seq < admitted.Seq {
			return session.ErrPoolFull
		}
	}
	return nil
}

func (e *Engine) startWorkspaceWithin(
	ctx context.Context, cur session.Session, ch SessionChannel, run runOptions,
) (session.Session, error) {
	if e.spawnTimeout <= 0 {
		return e.startWorkspace(ctx, cur, ch, run)
	}
	startCtx, cancel := context.WithTimeoutCause(ctx, e.spawnTimeout, ErrSpawnTimeout)
	defer cancel()
	cur, err := e.startWorkspace(startCtx, cur, ch, run)
	if errors.Is(context.Cause(startCtx), ErrSpawnTimeout) {
		return cur, ErrSpawnTimeout
	}
	return cur, err
}

func (e *Engine) startWorkspace(
	ctx context.Context, cur session.Session, ch SessionChannel, run runOptions,
) (session.Session, error) {
	spec, observe := run.spec(cur), run.observe
	if spec.Egress == nil || ch == nil || ch.Socket() == "" {
		return cur, provider.ErrEnforcerUnavailable
	}
	spec.Pool, spec.Session = cur.Pool, cur.ID
	egress := *spec.Egress
	egress.EventsSocket = ch.Socket()
	spec.Egress = &egress
	started := e.now()
	if err := e.startProvider(ctx, cur, spec); err != nil {
		return cur, err
	}
	if err := ctx.Err(); err != nil {
		return cur, err
	}
	if e.isStopping() {
		return cur, ErrShuttingDown
	}
	if err := e.audit(envelope.AuditSessionReady, cur.ID,
		e.readyData(spec.Image, e.now().Sub(started))); err != nil {
		return cur, err
	}
	return e.markRunBusy(cur, observe)
}

func (e *Engine) readyData(image string, took time.Duration) map[string]any {
	data := map[string]any{
		attrkey.ProviderName: e.providerName,
		attrkey.DurationMS:   max(took.Milliseconds(), 0),
	}
	if _, digest, pinned := strings.Cut(image, "@"); pinned {
		image = digest
	}
	if strings.HasPrefix(image, "sha256:") {
		data[attrkey.ContainerImageID] = image
	}
	return data
}

func (e *Engine) startProvider(ctx context.Context, cur session.Session, spec provider.Spec) error {
	if e.isStopping() {
		return ErrShuttingDown
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := e.reserveExpiry(cur); err != nil {
		return err
	}
	spawn := func() error { return e.provider.Spawn(ctx, spec) }
	if err := e.outsideLock(cur.ID, spawn); err != nil {
		return err
	}
	if e.isStopping() {
		return ErrShuttingDown
	}
	opts := provider.StartOptions{Policy: e.recordPolicy(len(spec.Egress.Config.Egress.Allow))}
	return e.outsideLock(cur.ID, func() error {
		return e.provider.Start(ctx, cur.Pool, cur.ID, opts)
	})
}

func (e *Engine) markRunBusy(cur session.Session, observe RunObserver) (session.Session, error) {
	ready, err := e.store.Transition(cur.ID, cur.State, session.StateReady, "")
	if err != nil {
		return cur, err
	}
	observe.state(ready)
	busy, err := e.store.Transition(ready.ID, ready.State, session.StateBusy, "")
	if err != nil {
		return ready, err
	}
	observe.state(busy)
	return busy, nil
}

func (e *Engine) recordPolicy(ruleCount int) provider.PolicyRecorder {
	return func(ctx context.Context, verdict provider.PolicyVerdict) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		e.mu.Lock()
		defer e.mu.Unlock()
		return e.audit(envelope.AuditPolicyApply, "", map[string]any{
			attrkey.PolicyAllowRuleCount: ruleCount,
			attrkey.PolicyGrantNames:     []string{},
			attrkey.PolicyVerifyResult:   verdict.Result,
		})
	}
}

func (e *Engine) endSession(
	ctx context.Context, cur session.Session, result session.EndResult, observe RunObserver,
) (session.Session, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	defer delete(e.runOwners, cur.ID)
	e.trackExpiry(cur, result, errors.Is(context.Cause(ctx), errSessionTTL))
	return e.endRunLocked(ctx, cur.ID, result, observe)
}

func (e *Engine) endRunLocked(
	ctx context.Context, id string, result session.EndResult, observe RunObserver,
) (session.Session, error) {
	if e.isStopping() {
		return session.Session{}, e.recordEndWhileStopping(id, result)
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	return e.endSessionLocked(cleanup, id, result, observe)
}

// Shutdown ends and reclaims every live session. A run that finished first
// still records its own outcome, which Shutdown keeps.
func (e *Engine) recordEndWhileStopping(id string, result session.EndResult) error {
	cur, err := e.load(id)
	if err != nil || !endable(cur.State) {
		return ErrShuttingDown
	}
	_, err = e.recordEnd(cur, result)
	return errors.Join(ErrShuttingDown, err)
}

func (e *Engine) isStopping() bool {
	return e.stopping || e.stopRequested != nil && e.stopRequested()
}

func (e *Engine) endSessionLocked(
	ctx context.Context, id string, result session.EndResult, observe RunObserver,
) (session.Session, error) {
	cur, err := e.commitRunEnd(id, result)
	var commitErr error
	if errors.Is(err, ErrRunPanic) {
		commitErr = err
		cur, err = e.resumePanickedEnd(id)
		observe = nil
	}
	if err == nil {
		notifyRunObserver(observe, session.Admission{Session: cur}, false)
		next, reclaimErr := e.reclaimRun(ctx, cur)
		return next, errors.Join(commitErr, reclaimErr)
	}
	return cur, errors.Join(commitErr, cleanupEndError(ctx, id, err, e.removeWhileRunning))
}

func (e *Engine) removeWhileRunning(ctx context.Context, id string) (outcome, error) {
	if e.isStopping() {
		return outcome{result: resultFailed}, ErrShuttingDown
	}
	if !e.runOwners[id] {
		return e.tryRemoveResources(ctx, id)
	}
	var out outcome
	e.removals[id] = true
	defer delete(e.removals, id)
	err := e.outsideLock(id, func() (err error) {
		out, err = e.tryRemoveProviderResources(ctx, id)
		return err
	})
	return e.closeReclaimed(id, out), err
}

func (e *Engine) commitRunEnd(id string, result session.EndResult) (_ session.Session, err error) {
	defer recoverRunPanic(&err)
	return e.endResultLocked(id, session.StateReclaiming, result)
}

func (e *Engine) resumePanickedEnd(id string) (_ session.Session, err error) {
	defer recoverRunPanic(&err)
	cur, err := e.load(id)
	if err != nil || cur.State == session.StateReclaiming {
		return cur, err
	}
	if cur.EndReason != "" {
		return e.commitRunEnd(id, session.EndResult{Reason: cur.EndReason, ExitCode: cur.ExitCode})
	}
	return e.commitRunEnd(id, session.EndResult{Reason: string(EndFailed)})
}

func notifyRunObserver(observe RunObserver, adm session.Admission, accepted bool) {
	defer func() { _ = recover() }()
	observe.emit(adm, accepted)
}

func (e *Engine) reclaimRun(
	ctx context.Context,
	cur session.Session,
) (next session.Session, err error) {
	next = cur
	defer func() {
		if recover() != nil {
			err = errors.Join(ErrRunPanic, ErrReclaimIncomplete)
		}
	}()
	next, closeErr, reclaimErr := e.attemptReclaimWith(ctx, cur, e.removeWhileRunning)
	if next.ID == "" {
		next = cur
	}
	return next, errors.Join(reclaimErr, closeErr)
}

// Interrupt ends a session that has no connected run owner.
func (e *Engine) Interrupt(ctx context.Context, id string) (session.Session, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.runOwners[id] {
		return session.Session{}, ErrHasOwner
	}
	if e.sweeps(id) {
		cur, err := e.load(id)
		return cur, errors.Join(err, ErrReclaimIncomplete)
	}
	return e.endRunLocked(ctx, id, session.EndResult{Reason: string(EndInterrupted)}, nil)
}

// An audit outage must not leave the workspace running.
func reclaimWithoutBookkeeping(ctx context.Context, id string, remove resourceRemover) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	out, err := remove(ctx, id)
	return errors.Join(out.closeErr, err, incompleteReclaim(out))
}

func incompleteReclaim(out outcome) error {
	if out.result == resultDeleted {
		return nil
	}
	return ErrReclaimIncomplete
}
