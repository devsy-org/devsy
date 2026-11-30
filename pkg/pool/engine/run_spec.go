package engine

import (
	"context"
	"errors"

	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
	"github.com/devsy-org/devsy/pkg/pool/specbuild"
)

type spawnSpec func(session.Session) provider.Spec

// RunWithSpec trusts the spec checked by specbuild.Prepare. A zero Built is
// refused before admission.
func (e *Engine) RunWithSpec(
	ctx context.Context, key string, job func(context.Context, string) error, built specbuild.Built,
) (session.Admission, error) {
	spec, ok := built.Spec()
	if !ok {
		return session.Admission{}, errors.New("run requires a prepared spawn spec")
	}
	wrapped := func(ctx context.Context, id string) (JobResult, error) {
		return JobResult{}, job(ctx, id)
	}
	opts := runOptions{spec: func(session.Session) provider.Spec { return spec }}
	return e.runObserved(ctx, key, wrapped, opts)
}
