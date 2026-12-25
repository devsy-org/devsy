package engine

import (
	"context"
	"errors"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
	"github.com/devsy-org/devsy/internal/pool/specbuild"
)

type spawnSpec func(session.Session) provider.Spec

// RunWithSpec trusts the spec checked by specbuild.Prepare. A zero Built is
// refused before admission.
func (e *Engine) RunWithSpec(
	ctx context.Context, key string, job func(context.Context, string) error, built specbuild.Built,
) (session.Admission, error) {
	return e.RunPrepared(ctx, key, resultJob(job), PreparedRun{Built: built})
}

// PreparedRun carries a checked spawn spec and optional progress observer.
type PreparedRun struct {
	Built   specbuild.Built
	Observe RunObserver
}

// RunPrepared records the job result and reports progress for a checked spec.
// It never uses Config.SpawnSpec.
func (e *Engine) RunPrepared(
	ctx context.Context, key string,
	job func(context.Context, string) (JobResult, error), prepared PreparedRun,
) (session.Admission, error) {
	spec, ok := prepared.Built.Spec()
	if !ok {
		return session.Admission{}, errors.New("run requires a prepared spawn spec")
	}
	if spec.Egress == nil {
		return session.Admission{}, provider.ErrEnforcerUnavailable
	}
	opts := runOptions{
		observe: prepared.Observe,
		spec:    func(session.Session) provider.Spec { return spec },
	}
	return e.runObserved(ctx, key, job, opts)
}
