package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"slices"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
)

type enforcedStart struct {
	scope   scope
	sidecar provider.Resource
	found   []provider.Resource
	policy  provider.PolicyRecorder
}

func (p *Provider) startEnforced(ctx context.Context, start enforcedStart) error {
	s := start.scope
	if err := p.requireEventsLease(s); err != nil {
		return err
	}
	if start.sidecar.Name != resourcePrefix+s.session+"-sidecar" {
		return provider.ErrEnforcerUnavailable
	}
	if len(start.found) != 1 {
		return p.existingEnforcedWorkspace(ctx, start)
	}
	network, err := p.prepareEnforcedStart(ctx, start)
	if err != nil {
		return p.rollbackEnforcedStart(ctx, s, err)
	}
	return p.verifyAndStart(ctx, start, network)
}

func (p *Provider) rollbackEnforcedStart(ctx context.Context, s scope, err error) error {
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

func (p *Provider) prepareEnforcedStart(
	ctx context.Context, start enforcedStart,
) (workspaceNetwork, error) {
	if err := p.checkLocalDaemon(ctx); err != nil {
		return workspaceNetwork{}, preflightError{unsupportedEgress(err)}
	}
	if p.waitReady == nil {
		return workspaceNetwork{}, provider.ErrEnforcerUnavailable
	}
	s := start.scope
	network, err := p.startNetwork(ctx, s)
	if err != nil {
		return workspaceNetwork{}, errors.Join(provider.ErrEnforcerUnavailable, err)
	}
	limits, err := decodeWorkspaceLimits(network.Labels)
	if err != nil {
		return workspaceNetwork{}, preflightError{err}
	}
	nets, err := p.startSidecarOnBridge(ctx, s, start.sidecar.UID, network)
	if err != nil {
		return workspaceNetwork{}, err
	}
	if err := p.awaitReady(ctx, s); err != nil {
		return workspaceNetwork{}, err
	}
	addr, err := p.runningSidecarAddress(ctx, start.sidecar.UID, nets)
	return workspaceNetwork{
		id: network.ID, addr: addr, info: network, sidecar: start.sidecar.UID, limits: limits,
	}, err
}

type workspaceNetwork struct {
	id      string
	addr    netip.Addr
	info    netInfo
	sidecar string
	limits  poolconfig.ResourceLimits
}

func (p *Provider) existingEnforcedWorkspace(ctx context.Context, start enforcedStart) error {
	state, _, err := p.inspectSidecar(ctx, start.sidecar.UID)
	if err != nil {
		return err
	}
	if !state.State.Running {
		err := fmt.Errorf(
			"%w: sidecar is stopped; reclaim the session",
			provider.ErrEnforcerUnavailable,
		)
		return p.rollbackEnforcedStart(ctx, start.scope, err)
	}
	found := start.found
	if len(found) == 2 {
		i := slices.IndexFunc(found, func(r provider.Resource) bool {
			return r.Kind == kindWorkspace && !notWorkspace(r) && isEnforced(r)
		})
		if i >= 0 {
			err := p.requireRunning(ctx, found[i].UID)
			if !errors.Is(err, provider.ErrNotRunning) {
				return err
			}
		}
	}
	return fmt.Errorf(
		"%w: reclaim the existing enforced session before retrying",
		provider.ErrEnforcerUnavailable,
	)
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
		return errors.Join(provider.ErrEnforcerUnavailable, readyFailure(err))
	}
	return nil
}

func readyFailure(err error) error {
	if errors.Is(err, channel.ErrProtocolMismatch) {
		return fmt.Errorf(
			"sidecar and pool protocol versions differ; use the sidecar image built with this pool: %w",
			err,
		)
	}
	return fmt.Errorf(
		"sidecar did not become ready; a native Linux Docker daemon is required: %w", err)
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
