package gateway

import (
	"context"
	"errors"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
)

// reconcileLoop re-reads the policy and checks that granted workspaces still
// exist, so a deletion outside this process cannot leave a session
// authorized for longer than one interval.
func (w *Worker) reconcileLoop(ctx context.Context) {
	ticker := time.NewTicker(w.opts.ReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.stop:
			return
		case <-ticker.C:
			w.reconcile(ctx)
		}
	}
}

func (w *Worker) reconcile(ctx context.Context) {
	w.syncFromDisk()
	if w.opts.Resolver == nil {
		return
	}
	for _, ref := range w.liveWorkspaces() {
		w.reconcileWorkspace(ctx, ref)
	}
}

// syncFromDisk adopts a policy another process wrote while the worker was
// starting, which the offline edit rules otherwise exclude.
func (w *Worker) syncFromDisk() {
	p, err := w.store.Load()
	if err != nil {
		log.Warnf("gateway reconcile could not read the policy: %v", err)

		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if p.Gateway.Generation != w.policy.Gateway.Generation {
		w.adopt(p)
	}
}

type workspaceRef struct {
	context string
	uid     string
	id      string
}

// liveWorkspaces lists each workspace that still has an unrevoked grant.
func (w *Worker) liveWorkspaces() []workspaceRef {
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := map[string]bool{}
	var refs []workspaceRef
	for _, g := range w.policy.Grants {
		key := g.Context + "\x00" + g.WorkspaceUID
		if g.Revoked || seen[key] {
			continue
		}
		seen[key] = true
		refs = append(
			refs,
			workspaceRef{context: g.Context, uid: g.WorkspaceUID, id: g.WorkspaceID},
		)
	}

	return refs
}

func (w *Worker) reconcileWorkspace(ctx context.Context, ref workspaceRef) {
	info, err := w.opts.Resolver.Lookup(ctx, ref.context, ref.uid)
	switch {
	case errors.Is(err, ErrWorkspaceGone):
		w.mutateQuiet(ctx, Mutation{
			Kind: MutRevokeWorkspace, Context: ref.context, WorkspaceUID: ref.uid,
		})
	case err != nil:
		log.Debugf("gateway reconcile could not look up workspace %s: %v", ref.uid, err)
	case info.ID != "" && info.ID != ref.id:
		w.mutateQuiet(ctx, Mutation{
			Kind:         MutSetDisplayID,
			Context:      ref.context,
			WorkspaceUID: ref.uid,
			WorkspaceID:  info.ID,
		})
	}
}

func (w *Worker) mutateQuiet(ctx context.Context, m Mutation) {
	if _, _, err := w.Mutate(ctx, m); err != nil {
		log.Warnf("gateway reconcile %s failed: %v", m.Kind, err)
	}
}
