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
	for ref, ids := range w.liveWorkspaces() {
		w.reconcileWorkspace(ctx, ref, ids)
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
func (w *Worker) liveWorkspaces() map[workspaceRef][]string {
	w.mu.Lock()
	defer w.mu.Unlock()
	refs := map[workspaceRef][]string{}
	for _, a := range w.policy.Workspaces {
		refs[workspaceRef{context: a.Context, uid: a.WorkspaceUID}] = nil
	}
	for _, g := range w.policy.Grants {
		if !g.Revoked {
			refs[workspaceRef{context: g.Context, uid: g.WorkspaceUID}] = nil
		}
	}
	// Revoked grants remain visible in gateway list, but by themselves
	// do not make a workspace eligible for a lookup.
	for _, g := range w.policy.Grants {
		ref := workspaceRef{context: g.Context, uid: g.WorkspaceUID}
		if ids, ok := refs[ref]; ok {
			refs[ref] = append(ids, g.WorkspaceID)
		}
	}

	return refs
}

func (w *Worker) reconcileWorkspace(ctx context.Context, ref workspaceRef, ids []string) {
	info, err := w.opts.Resolver.Lookup(ctx, ref.context, ref.uid)
	switch {
	case errors.Is(err, ErrWorkspaceGone):
		w.mutateQuiet(ctx, Mutation{
			Kind: MutRevokeWorkspace, Context: ref.context, WorkspaceUID: ref.uid,
		})
	case err != nil:
		log.Debugf("gateway reconcile could not look up workspace %s: %v", ref.uid, err)
	case info.ID != "" && slices.ContainsFunc(ids, func(id string) bool { return id != info.ID }):
		w.mutateQuiet(ctx, Mutation{
			Kind:         MutSetDisplayID,
			Context:      ref.context,
			WorkspaceUID: ref.uid,
			WorkspaceID:  info.ID,
		})
	}
}

func (w *Worker) mutateQuiet(ctx context.Context, m Mutation) {
	if _, _, err := w.Mutate(ctx, m); err != nil && !errors.Is(err, ErrWorkerStopping) {
		log.Warnf("gateway reconcile %s failed: %v", m.Kind, err)
	}
}
