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
// committed. A repeat key only returns its admission. When a new admission
// cannot be promoted immediately, Run ends it and returns session.ErrPoolFull.
// The spawn spec must supply the immutable workspace image ID in Image.
func (e *Engine) Run(
	ctx context.Context, key string, job func(context.Context, string) error,
) (session.Admission, error) {
	if !e.runConfigured() || job == nil {
		return session.Admission{}, errors.New(
			"run requires channels, a spawn spec builder and a job",
		)
	}
	adm, ch, runErr := e.startRun(ctx, key)
	if adm.Session.ID == "" || adm.Existing {
		return adm, runErr
	}
	if runErr == nil && ctx.Err() == nil {
		runErr = job(ctx, adm.Session.ID)
	}
	reason, runErr := runOutcome(ctx, runErr)
	cur, endErr := e.endSession(ctx, adm.Session.ID, reason, ch)
	if cur.ID != "" {
		adm.Session = cur
	}
	return adm, errors.Join(runErr, endErr)
}

func (e *Engine) runConfigured() bool {
	return e.channels != nil && e.spawnSpec != nil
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

func (e *Engine) startRun(
	ctx context.Context,
	key string,
) (session.Admission, SessionChannel, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	adm, err := e.store.Admit(key)
	if err != nil {
		return session.Admission{}, nil, err
	}
	if adm.Session.Pool != e.pool {
		return session.Admission{}, nil, ErrForeignPool
	}
	if adm.Existing {
		return adm, nil, nil
	}
	if err := ctx.Err(); err != nil {
		return adm, nil, err
	}
	cur, err := e.promoteRun(adm.Session)
	if err != nil {
		return adm, nil, err
	}
	adm.Session = cur
	ch, err := e.channels.Open(cur)
	if err != nil {
		return adm, ch, err
	}
	adm.Session, err = e.startWorkspace(ctx, cur, ch)
	return adm, ch, err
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
	ctx context.Context, cur session.Session, ch SessionChannel,
) (session.Session, error) {
	spec := e.spawnSpec(cur)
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
	ctx context.Context, id string, reason EndReason, ch SessionChannel,
) (session.Session, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	cur, err := e.endLocked(id, session.StateReclaiming, reason)
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), cleanupTimeout)
	defer cancel()
	if err == nil {
		cur, err = e.attemptReclaim(cleanup, cur)
	}
	if cur.ID == "" && !errors.Is(err, ErrForeignPool) {
		// Even when the end cannot be committed, the workspace must stop.
		if out := e.removeResources(cleanup, id); out.result != resultDeleted {
			err = errors.Join(err, ErrReclaimIncomplete)
		}
	}
	if ch != nil {
		err = errors.Join(err, ch.Close())
	}
	return cur, err
}
