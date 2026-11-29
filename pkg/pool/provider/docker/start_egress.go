package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"

	"github.com/devsy-org/devsy/pkg/pool/egress/sidecar"
	"github.com/devsy-org/devsy/pkg/pool/provider"
)

func (p *Provider) startEnforced(
	ctx context.Context, s scope, enforcer provider.Resource, found []provider.Resource,
) error {
	if err := p.requireEventsLease(s); err != nil {
		return err
	}
	err := p.startThroughEnforcer(ctx, s, enforcer, found)
	if err == nil {
		return nil
	}
	if isPreflight(err) {
		return err
	}
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.bound)
	defer cancel()
	if rollbackErr := p.sweepUntilQuiet(cleanup, s, kinds[:1]); rollbackErr != nil {
		return errors.Join(err, ErrReclaimIncomplete, rollbackErr)
	}
	return err
}

func (p *Provider) startThroughEnforcer(
	ctx context.Context, s scope, enforcer provider.Resource, found []provider.Resource,
) error {
	if p.waitReady == nil {
		return provider.ErrEnforcerUnavailable
	}
	if enforcer.Name != resourcePrefix+s.session+"-sidecar" || len(found) > 2 {
		return fmt.Errorf(
			"%w: unexpected enforced session containers",
			provider.ErrEnforcerUnavailable,
		)
	}
	network, err := p.startNetwork(ctx, s)
	if err != nil {
		return errors.Join(provider.ErrEnforcerUnavailable, err)
	}
	nets, err := p.startSidecarOnBridge(ctx, s, enforcer.UID, network)
	if err != nil {
		return err
	}
	if err := p.awaitReady(ctx, s); err != nil {
		return err
	}
	addr, err := p.runningSidecarAddress(ctx, enforcer.UID, nets)
	if err != nil {
		return err
	}
	spec := provider.Spec{Pool: s.pool, Session: s.session, Image: enforcer.Labels[workspaceImage]}
	return p.startEnforcedWorkspace(ctx, spec, found, workspaceNetwork{network.ID, addr})
}

type workspaceNetwork struct {
	id   string
	addr netip.Addr
}

func (p *Provider) startEnforcedWorkspace(
	ctx context.Context, spec provider.Spec, found []provider.Resource, network workspaceNetwork,
) error {
	i := slices.IndexFunc(found, func(r provider.Resource) bool {
		return !notWorkspace(r) && r.Labels[enforcedLabel] == egressEnabled
	})
	if i >= 0 {
		return p.startWorkspace(ctx, scope{pool: spec.Pool, session: spec.Session}, found[i].UID)
	}
	if len(found) != 1 {
		return fmt.Errorf(
			"%w: unexpected workspace in enforced session",
			provider.ErrEnforcerUnavailable,
		)
	}
	return p.createAndStartWorkspace(ctx, spec, network.id, network.addr)
}

func (p *Provider) startNetwork(ctx context.Context, s scope) (netInfo, error) {
	found, err := p.find(ctx, kinds[1:], s)
	if err != nil {
		return netInfo{}, err
	}
	if len(found) != 1 {
		return netInfo{}, errors.New("enforced session needs exactly one session network")
	}
	return p.inspectSessionNet(ctx, found[0].UID, s, true)
}

func (p *Provider) awaitReady(ctx context.Context, s scope) error {
	ctx, cancel := context.WithTimeout(ctx, p.readyBound)
	defer cancel()
	err := p.waitReady(ctx, s.session)
	if err = errors.Join(err, ctx.Err()); err != nil {
		return errors.Join(provider.ErrEnforcerUnavailable, fmt.Errorf(
			"sidecar did not become ready; a native Linux Docker daemon is required: %w", err))
	}
	return nil
}

type sidecarNetworks struct{ session, bridge netInfo }

func (p *Provider) startSidecarOnBridge(
	ctx context.Context, s scope, id string, network netInfo,
) (sidecarNetworks, error) {
	var nets sidecarNetworks
	var startErr error
	err := p.withBridge(ctx, s.pool, func(bridge netInfo) error {
		nets = sidecarNetworks{network, bridge}
		startErr = p.startSidecar(ctx, s, id, nets)
		return startErr
	})
	if err != nil && !errors.Is(err, startErr) {
		return sidecarNetworks{}, errors.Join(provider.ErrEnforcerUnavailable, err)
	}
	return nets, err
}

func (p *Provider) startSidecar(
	ctx context.Context, s scope, id string, nets sidecarNetworks,
) error {
	state, _, err := p.inspectSidecar(ctx, id)
	if err != nil {
		return err
	}
	if state.State.Running {
		return nil
	}
	if state.State.Status != "created" {
		return fmt.Errorf("%w: sidecar cannot restart from state %q; reclaim the session",
			provider.ErrEnforcerUnavailable, state.State.Status)
	}
	if err := p.prepareSidecarStart(ctx, s, state, nets); err != nil {
		return err
	}
	if _, err := p.docker.Run(ctx, nounContainer, verbStart, "--", id); err != nil {
		return fmt.Errorf("start egress sidecar: %w", err)
	}
	return nil
}

type sidecarState struct {
	ID              string `json:"Id"`
	NetworkSettings containerNetworkSettings
	State           containerRunState
}

type containerRunState struct {
	Running bool
	Status  string
}

func (p *Provider) inspectSidecar(ctx context.Context, id string) (sidecarState, []byte, error) {
	raw, err := p.docker.Run(ctx, nounContainer, "inspect", "--", id)
	if err != nil {
		return sidecarState{}, nil, err
	}
	var inspected []sidecarState
	if err := json.Unmarshal(raw, &inspected); err != nil {
		return sidecarState{}, nil, fmt.Errorf("inspect egress sidecar: %w", err)
	}
	if len(inspected) != 1 || inspected[0].ID != id {
		return sidecarState{}, nil, fmt.Errorf(
			"%w: sidecar inspect identity does not match", provider.ErrEnforcerUnavailable,
		)
	}
	return inspected[0], raw, nil
}

func (p *Provider) prepareSidecarStart(
	ctx context.Context, s scope, state sidecarState, nets sidecarNetworks,
) error {
	attached := state.NetworkSettings.Networks
	if endpoint, ok := attached[nets.session.Name]; !ok ||
		(endpoint.NetworkID != "" && endpoint.NetworkID != nets.session.ID) {
		return fmt.Errorf(
			"%w: sidecar is not attached to its verified session network",
			provider.ErrEnforcerUnavailable,
		)
	}
	for name := range attached {
		if name != nets.session.Name && name != nets.bridge.Name {
			return fmt.Errorf(
				"%w: sidecar has an unexpected network attachment",
				provider.ErrEnforcerUnavailable,
			)
		}
	}
	if err := p.refreshEgressPlan(ctx, s, nets); err != nil {
		return errors.Join(provider.ErrEnforcerUnavailable, err)
	}
	_, err := p.docker.Run(ctx, kindNetwork, verbConnect, "--", nets.bridge.ID, state.ID)
	return err
}

func (p *Provider) refreshEgressPlan(ctx context.Context, s scope, nets sidecarNetworks) error {
	plan, err := p.makeEgressPlan(ctx, s, nets.session, nets.bridge)
	if err != nil {
		return err
	}
	if err := p.checkConfigDirs(s); err != nil {
		return err
	}
	path := p.configPath(s)
	cfg, err := loadPrivateEgressConfig(path)
	if err != nil {
		return err
	}
	deny := alwaysDeny(append(plan.other, plan.session), plan.bridge)
	oldDeny := cfg.AlwaysDeny
	cfg.AlwaysDeny = deny
	if err := plan.validateBind(cfg); err != nil {
		return err
	}
	if slices.Equal(oldDeny, deny) {
		return nil
	}
	return p.persistEgressConfig(s, cfg, plan)
}

func loadPrivateEgressConfig(path string) (sidecar.Config, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return sidecar.Config{}, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != configMode || !callerOwns(info) {
		return sidecar.Config{}, errors.New("invalid private egress config")
	}
	return sidecar.Load(path)
}

func (p *Provider) runningSidecarAddress(
	ctx context.Context, id string, nets sidecarNetworks,
) (netip.Addr, error) {
	state, raw, err := p.inspectSidecar(ctx, id)
	if err != nil {
		return netip.Addr{}, err
	}
	attached := state.NetworkSettings.Networks
	if !state.State.Running || len(attached) != 2 ||
		attached[nets.session.Name].NetworkID != nets.session.ID ||
		attached[nets.bridge.Name].NetworkID != nets.bridge.ID {
		return netip.Addr{}, fmt.Errorf(
			"%w: running sidecar needs only its session network and verified outbound bridge",
			provider.ErrEnforcerUnavailable,
		)
	}
	addr, err := verifiedSidecarAddress(raw, nets.session)
	if err != nil {
		return netip.Addr{}, errors.Join(provider.ErrEnforcerUnavailable, err)
	}
	return addr, nil
}

func verifiedSidecarAddress(raw []byte, network netInfo) (netip.Addr, error) {
	sub, err := network.ipv4Subnet(true)
	if err != nil {
		return netip.Addr{}, err
	}
	return parseSidecarAddress(raw, network.ID, sub)
}

func (p *Provider) createAndStartWorkspace(
	ctx context.Context, spec provider.Spec, networkID string, addr netip.Addr,
) error {
	if err := provider.CheckImage(spec.Image); err != nil {
		return err
	}
	root, err := p.poolRoot(spec.Pool)
	if err != nil {
		return err
	}
	args, err := egressWorkspaceCreateArgs(spec, networkID, root, addr)
	if err != nil {
		return err
	}
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.createBound)
	defer cancel()
	out, err := p.step(ctx, run, args)
	if err != nil {
		return err
	}
	id, err := parseID(out)
	if err != nil {
		return err
	}
	return p.startWorkspace(ctx, scope{pool: spec.Pool, session: spec.Session}, id)
}
