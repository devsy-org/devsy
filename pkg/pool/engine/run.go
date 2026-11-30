package engine

import (
	"context"
	"errors"
	"time"

	"github.com/devsy-org/devsy-signals/attrkey"
	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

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
	return e.run(ctx, key, job, e.spawnSpec)
}

func (e *Engine) run(
	ctx context.Context, key string, job func(context.Context, string) error, spec spawnSpec,
) (session.Admission, error) {
	if e.channels == nil || spec == nil || job == nil {
		return session.Admission{}, errors.New(
			"run requires channels, a spawn spec builder and a job",
		)
	}
	start, runErr := e.startRun(ctx, key, spec)
	adm := start.admission
	if !start.shouldEnd {
		return adm, runErr
	}
	if runErr == nil && ctx.Err() == nil {
		runErr = job(ctx, adm.Session.ID)
	}
	reason, runErr := runOutcome(ctx, runErr)
	cur, endErr := e.endSession(ctx, adm.Session.ID, reason)
	if cur.ID != "" {
		adm.Session = cur
	}
	return adm, errors.Join(runErr, endErr)
}

func runOutcome(ctx context.Context, err error) (EndReason, error) {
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
}

func (e *Engine) startRun(ctx context.Context, key string, spec spawnSpec) (runStart, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.isStopping() {
		return runStart{}, ErrShuttingDown
	}
	return e.startRunLocked(ctx, key, spec)
}

func (e *Engine) startRunLocked(ctx context.Context, key string, spec spawnSpec) (runStart, error) {
	adm, err := e.store.Admit(key)
	if err != nil {
		return runStart{}, err
	}
	if adm.Session.Pool != e.pool {
		return runStart{}, ErrForeignPool
	}
	start := runStart{admission: adm}
	if adm.Existing && adm.Session.State != session.StateQueued {
		return start, nil
	}
	if err := ctx.Err(); err != nil {
		return e.endUnpromotedRun(ctx, start, err)
	}
	cur, err := e.promoteRun(adm.Session)
	if err != nil {
		return e.endUnpromotedRun(ctx, start, err)
	}
	start.shouldEnd = true
	start.admission.Session = cur
	ch, err := e.channels.Open(cur)
	if err != nil {
		return start, err
	}
	e.openChannels[cur.ID] = ch
	start.admission.Session, err = e.startWorkspace(ctx, cur, ch, spec(cur))
	return start, err
}

func (e *Engine) endUnpromotedRun(
	ctx context.Context, start runStart, cause error,
) (runStart, error) {
	reason, runErr := runOutcome(ctx, cause)
	cur, endErr := e.endRunLocked(ctx, start.admission.Session.ID, reason)
	if cur.ID != "" {
		start.admission.Session = cur
	}
	return start, errors.Join(runErr, endErr)
}

func (e *Engine) promoteRun(admitted session.Session) (session.Session, error) {
	if err := e.requireFirstInQueue(admitted); err != nil {
		return session.Session{}, err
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
	for _, s := range all {
		if s.State == session.StateQueued && s.Seq < admitted.Seq {
			return session.ErrPoolFull
		}
	}
	return nil
}

func (e *Engine) startWorkspace(
	ctx context.Context, cur session.Session, ch SessionChannel, spec provider.Spec,
) (session.Session, error) {
	if spec.Egress == nil || ch == nil || ch.Socket() == "" {
		return cur, provider.ErrEnforcerUnavailable
	}
	spec.Pool, spec.Session = cur.Pool, cur.ID
	egress := *spec.Egress
	egress.EventsSocket = ch.Socket()
	spec.Egress = &egress
	started := e.now()
	if err := e.provider.Spawn(ctx, spec); err != nil {
		return cur, err
	}
	opts := provider.StartOptions{Policy: e.recordPolicy(len(egress.Config.Egress.Allow))}
	if err := e.provider.Start(ctx, cur.Pool, cur.ID, opts); err != nil {
		return cur, err
	}
	if err := ctx.Err(); err != nil {
		return cur, err
	}
	if err := e.audit(envelope.AuditSessionReady, cur.ID, map[string]any{
		attrkey.ProviderName:     "docker",
		attrkey.ContainerImageID: spec.Image,
		attrkey.DurationMS:       max(e.now().Sub(started).Milliseconds(), 0),
	}); err != nil {
		return cur, err
	}
	return e.markRunBusy(cur)
}

func (e *Engine) markRunBusy(cur session.Session) (session.Session, error) {
	ready, err := e.store.Transition(cur.ID, cur.State, session.StateReady, "")
	if err != nil {
		return cur, err
	}
	busy, err := e.store.Transition(ready.ID, ready.State, session.StateBusy, "")
	if err != nil {
		return ready, err
	}
	return busy, nil
}

func (e *Engine) recordPolicy(ruleCount int) provider.PolicyRecorder {
	return func(ctx context.Context, verdict provider.PolicyVerdict) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		return e.audit(envelope.AuditPolicyApply, "", map[string]any{
			attrkey.PolicyAllowRuleCount: ruleCount,
			attrkey.PolicyGrantNames:     []string{},
			attrkey.PolicyVerifyResult:   verdict.Result,
		})
	}
}

func (e *Engine) endSession(
	ctx context.Context, id string, reason EndReason,
) (session.Session, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.endRunLocked(ctx, id, reason)
}

func (e *Engine) endRunLocked(
	ctx context.Context, id string, reason EndReason,
) (session.Session, error) {
	if e.isStopping() {
		return session.Session{}, ErrShuttingDown
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	return e.endSessionLocked(cleanup, id, reason)
}

func (e *Engine) isStopping() bool {
	return e.stopping || e.stopRequested != nil && e.stopRequested()
}

func (e *Engine) endSessionLocked(
	ctx context.Context, id string, reason EndReason,
) (session.Session, error) {
	cur, err := e.endLocked(id, session.StateReclaiming, reason)
	if err == nil {
		next, closeErr, reclaimErr := e.attemptReclaim(ctx, cur)
		return next, errors.Join(reclaimErr, closeErr)
	} else if errors.Is(err, ErrAuditFailed) {
		err = errors.Join(err, e.reclaimAfterAuditFailure(ctx, id))
	}
	return cur, err
}

// An audit outage must not leave the workspace running.
func (e *Engine) reclaimAfterAuditFailure(ctx context.Context, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	out := e.removeResources(ctx, id)
	if out.result != resultDeleted {
		return errors.Join(out.closeErr, ErrReclaimIncomplete)
	}
	return out.closeErr
}
