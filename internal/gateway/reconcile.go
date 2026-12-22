package gateway

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/devsy-org/devsy/pkg/log"
)

// startReconcile runs the reconcile loop under its own context, which
// shutdown cancels and waits for.
func (w *Worker) startReconcile(parent context.Context) {
	ctx, cancel := context.WithCancel(parent)
	done := make(chan struct{})
	w.reconcileStop, w.reconcileDone = cancel, done
	go func() {
		defer close(done)
		w.reconcileLoop(ctx)
	}()
}

func (w *Worker) stopReconcile() {
	if w.reconcileStop == nil {
		return
	}
	w.reconcileStop()
	<-w.reconcileDone
}

// reconcileLoop re-reads the policy and checks, on each interval, that
// granted workspaces still exist. It is a poll: a deletion made outside this
// process is noticed on the next pass, and a slow or failing lookup delays it.
func (w *Worker) reconcileLoop(ctx context.Context) {
	ticker := time.NewTicker(w.opts.ReconcileInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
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
//
// It reads under w.mu: a read taken before a control mutation committed
// would otherwise reach adopt after that mutation was acknowledged and undo
// it.
func (w *Worker) syncFromDisk() {
	w.mu.Lock()
	defer w.mu.Unlock()
	p, err := w.store.Load()
	if err != nil {
		log.Warnf("gateway reconcile could not read the policy: %v", err)

		return
	}
	if p.Gateway.Generation != w.policy.Gateway.Generation {
		w.adopt(p)
	}
}

type workspaceRef struct {
	context string
	uid     string
}

// liveWorkspaces lists each workspace that still has an unrevoked grant or an
// access record. The record stays after every grant of a workspace is revoked,
// so a record alone must be checked too, or it outlives a deleted workspace.
func (w *Worker) liveWorkspaces() []workspaceRef {
	w.mu.Lock()
	defer w.mu.Unlock()
	seen := map[string]bool{}
	var refs []workspaceRef
	add := func(ref workspaceRef) {
		key := ref.context + "\x00" + ref.uid
		if !seen[key] {
			seen[key] = true
			refs = append(refs, ref)
		}
	}
	for _, g := range w.policy.Grants {
		if !g.Revoked {
			add(workspaceRef{context: g.Context, uid: g.WorkspaceUID})
		}
	}
	for _, a := range w.policy.Workspaces {
		add(workspaceRef{context: a.Context, uid: a.WorkspaceUID})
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
	case info.ID != "" && w.displayIDStale(ref, info.ID):
		w.mutateQuiet(ctx, Mutation{
			Kind:         MutSetDisplayID,
			Context:      ref.context,
			WorkspaceUID: ref.uid,
			WorkspaceID:  info.ID,
		})
	}
}

func (w *Worker) displayIDStale(ref workspaceRef, id string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()

	return slices.ContainsFunc(w.policy.Grants, func(g Grant) bool {
		return g.Context == ref.context && g.WorkspaceUID == ref.uid && g.WorkspaceID != id
	})
}

func (w *Worker) mutateQuiet(ctx context.Context, m Mutation) {
	if _, _, err := w.Mutate(ctx, m); err != nil && !errors.Is(err, ErrWorkerStopping) {
		log.Warnf("gateway reconcile %s failed: %v", m.Kind, err)
	}
}
