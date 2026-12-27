package docker

import (
	"context"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

const verbStart = "start"

func notWorkspace(r provider.Resource) bool {
	role, labelled := r.Labels[provider.LabelRole]
	return labelled && role != provider.RoleWorkspace
}

func isEnforced(r provider.Resource) bool {
	return strings.EqualFold(r.Labels[enforcedLabel], egressEnabled)
}

func isEnforcer(r provider.Resource) bool { return r.Kind == kindSidecar && isEnforced(r) }

// Start starts the session's workspace after its enforcer, if present.
func (p *Provider) Start(
	ctx context.Context, pool, sessionID string, opts provider.StartOptions,
) error {
	if err := p.checkPoolLocked(ctx, pool); err != nil {
		return err
	}
	if !session.OwnsID(pool, sessionID) {
		return provider.ErrInvalidSession
	}
	unlock, err := p.locks.lock(ctx, sessionID)
	if err != nil {
		return err
	}
	defer unlock()
	s := scope{pool: pool, session: sessionID}
	if err := p.checkPolicyRecorder(s, opts); err != nil {
		return err
	}
	return p.startOwned(ctx, s, opts)
}

func (p *Provider) startOwned(ctx context.Context, s scope, opts provider.StartOptions) error {
	if err := p.refuseOtherRoot(ctx, s); err != nil {
		return err
	}
	found, err := p.find(ctx, kinds[:1], s)
	if err != nil {
		return err
	}
	if i := slices.IndexFunc(found, isEnforcer); i >= 0 {
		if opts.Policy == nil {
			return provider.ErrPolicyRecorderRequired
		}
		return p.startEnforced(
			ctx,
			enforcedStart{scope: s, sidecar: found[i], found: found, policy: opts.Policy},
		)
	}
	return p.startWorkspaces(ctx, s, found)
}

func (p *Provider) checkPolicyRecorder(s scope, opts provider.StartOptions) error {
	if opts.Policy != nil {
		return nil
	}
	// Enforced Spawn writes this before creating any container.
	_, err := os.Lstat(p.configPath(s))
	if !errors.Is(err, os.ErrNotExist) {
		return provider.ErrPolicyRecorderRequired
	}
	return nil
}

func (p *Provider) startWorkspaces(ctx context.Context, s scope, found []provider.Resource) error {
	found = slices.DeleteFunc(found, notWorkspace)
	if len(found) == 0 {
		return provider.ErrNotFound
	}
	for _, r := range found {
		if isEnforced(r) {
			return provider.ErrEnforcerUnavailable
		}
		if err := p.startWorkspace(ctx, s, r.UID); err != nil {
			return err
		}
	}
	return nil
}

func (p *Provider) startWorkspace(ctx context.Context, s scope, id string) error {
	if _, err := p.docker.Run(ctx, nounContainer, verbStart, "--", id); err != nil {
		return fmt.Errorf("start workspace of session %s: %w", s.session, err)
	}
	return nil
}
