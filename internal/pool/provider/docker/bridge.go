package docker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/provider"
)

func (p *Provider) ensureBridge(ctx context.Context, pool string) (subnet, error) {
	var sub subnet
	err := p.withBridge(ctx, pool, func(n netInfo) error {
		var err error
		sub, err = n.subnet()
		return err
	})
	return sub, err
}

// withBridge holds the lock from verification through use. A caller must only
// report a missing network when it can safely retry with a replacement.
func (p *Provider) withBridge(
	ctx context.Context, pool string, use func(netInfo) error, onFailure ...func(error) error,
) error {
	unlock, err := p.lockBridge(ctx, pool)
	if err != nil {
		return preflightError{err}
	}
	defer unlock()
	ran := false
	err = p.useBridge(ctx, pool, func(n netInfo) error {
		ran = true
		return use(n)
	})
	if missingBridge(err) {
		if err = ctx.Err(); err == nil {
			err = p.useBridge(ctx, pool, use)
		}
	}
	if ran {
		err = unwrapPreflight(err)
	}
	if err != nil && len(onFailure) > 0 && !isPreflight(err) {
		return onFailure[0](err)
	}
	return err
}

func isPreflight(err error) bool {
	_, ok := errors.AsType[preflightError](err)
	return ok
}

// unwrapPreflight drops the marker once use has run, because the caller's
// rollback is then needed for what use created.
func unwrapPreflight(err error) error {
	if refused, ok := errors.AsType[preflightError](err); ok {
		return refused.error
	}
	return err
}

// preflightError marks a refusal that came before anything was created, so a
// caller's rollback must not remove what was already there.
type preflightError struct{ error }

func (e preflightError) Unwrap() error { return e.error }

func (p *Provider) useBridge(ctx context.Context, pool string, use func(netInfo) error) error {
	root, err := p.poolRoot(pool)
	if err != nil {
		return preflightError{err}
	}
	if err := p.verifyRoot(ctx, pool, root); err != nil {
		return preflightError{err}
	}
	n, err := p.findBridge(ctx, pool)
	if err != nil {
		return preflightError{err}
	}
	if n.ID == "" {
		n, err = p.createBridge(ctx, pool)
		if err != nil {
			return err
		}
	}
	return use(n)
}

func missingBridge(err error) bool {
	return dockerReports(err, "network") && dockerReports(err, "not found")
}

func (p *Provider) createBridge(ctx context.Context, pool string) (netInfo, error) {
	name := bridgeName(pool)
	root, err := p.poolRoot(pool)
	if err != nil {
		return netInfo{}, err
	}
	_, createErr := p.docker.Run(ctx, kindNetwork, verbCreate, "--opt", optICC+"="+iccDisabled,
		"--label", provider.LabelShared+"="+pool, "--label", provider.LabelRoot+"="+root,
		"--", name)
	if createErr != nil && !bridgeCreateRace(createErr, name) {
		return netInfo{}, mapCreateError(createErr)
	}
	n, err := p.findBridge(ctx, pool)
	if err != nil || n.ID != "" {
		return n, err
	}
	if createErr != nil {
		return netInfo{}, createErr
	}
	return netInfo{}, fmt.Errorf("outbound bridge %q missing after create", name)
}

func bridgeCreateRace(err error, name string) bool {
	return dockerReports(err, name) &&
		(dockerReports(err, "already exists") || dockerReports(err, "already in use"))
}

// ReleaseShared implements provider.Provider.
func (p *Provider) ReleaseShared(ctx context.Context, pool string) error {
	if err := p.checkPoolLocked(ctx, pool); err != nil {
		return err
	}
	unlock, err := p.lockBridge(ctx, pool)
	if err != nil {
		return err
	}
	defer unlock()
	return p.releaseUnusedBridge(ctx, pool)
}

func (p *Provider) releaseUnusedBridge(ctx context.Context, pool string) error {
	found, err := p.find(ctx, kinds[:1], scope{pool: pool})
	if err != nil || len(found) > 0 {
		return err
	}
	err = p.releaseBridge(ctx, pool)
	if errors.Is(err, provider.ErrSharedInUse) {
		slog.DebugContext(ctx, "outbound bridge still in use", "pool", pool)
		return nil
	}
	return err
}

// releaseBridge also removes an idle bridge from an older build that has no
// root label, so reclaiming its sessions clears the pool for enforced use. A
// bridge of another root is never removed.
func (p *Provider) releaseBridge(ctx context.Context, pool string) error {
	n, err := p.findBridgeFor(ctx, pool, true)
	if err != nil || n.ID == "" {
		return err
	}
	_, err = p.docker.Run(ctx, kindNetwork, "rm", "--", n.ID)
	if dockerReports(err, "has active endpoints") {
		return provider.ErrSharedInUse
	}
	return err
}

func (p *Provider) findBridge(ctx context.Context, pool string) (netInfo, error) {
	return p.findBridgeFor(ctx, pool, false)
}

func (p *Provider) findBridgeFor(
	ctx context.Context, pool string, legacyOK bool,
) (netInfo, error) {
	name := bridgeName(pool)
	ids, err := p.bridgeIDs(ctx, pool)
	if err != nil || len(ids) == 0 {
		return netInfo{}, err
	}
	if len(ids) != 1 {
		return netInfo{}, fmt.Errorf("refusing outbound bridge %q: multiple candidates", name)
	}
	raw, err := p.docker.Run(ctx, kindNetwork, "inspect", "--format", "{{json .}}", "--", ids[0])
	if err != nil {
		return netInfo{}, err
	}
	n, err := parseNetwork(raw)
	if err != nil {
		return netInfo{}, err
	}
	if err := n.verifyBridge(pool, ids[0]); err != nil {
		return netInfo{}, fmt.Errorf("refusing outbound bridge %q: %w", name, err)
	}
	if err := p.checkBridgeRoot(n, pool, legacyOK); err != nil {
		return netInfo{}, err
	}
	return n, nil
}

func (p *Provider) checkBridgeRoot(n netInfo, pool string, legacyOK bool) error {
	root, err := p.poolRoot(pool)
	if err != nil {
		return err
	}
	got := n.Labels[provider.LabelRoot]
	if legacyOK && got == "" {
		return nil
	}
	if got != root {
		return fmt.Errorf(
			"refusing outbound bridge %q: %w", n.Name, rootMismatch(pool, root, got),
		)
	}
	return nil
}

func (p *Provider) bridgeIDs(ctx context.Context, pool string) ([]string, error) {
	k, _ := kindFor(kindNetwork)
	named, err := p.filteredIDs(ctx, k, []string{"--filter", "name=^" + bridgeName(pool) + "$"})
	if err != nil {
		return nil, err
	}
	labelled, err := p.filteredIDs(
		ctx,
		k,
		[]string{"--filter", "label=" + provider.LabelShared + "=" + pool},
	)
	if err != nil {
		return nil, err
	}
	named = append(named, labelled...)
	slices.Sort(named)
	return slices.Compact(named), nil
}

func (n netInfo) verifyBridge(pool, id string) error {
	if n.ID != id {
		return errors.New("network identity does not match")
	}
	return n.checkBridge(pool)
}

func dockerReports(err error, message string) bool {
	var ce *CommandError
	return errors.As(err, &ce) && strings.Contains(strings.ToLower(ce.Stderr), message)
}
