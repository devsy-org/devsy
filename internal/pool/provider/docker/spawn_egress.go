package docker

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

const (
	verbConnect    = "connect"
	isolationMajor = 28
)

func (p *Provider) spawnEnforced(ctx context.Context, spec provider.Spec) error {
	if err := p.prepareEgress(ctx, spec); err != nil {
		return err
	}
	s := scope{pool: spec.Pool, session: spec.Session}
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.createBound)
	defer cancel()
	var pending pendingEgress
	return p.withBridge(run, spec.Pool, func(bridge netInfo) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if !pending.started {
			if err := p.refuseExisting(ctx, spec); err != nil {
				return err
			}
			pending.started = true
		}
		return p.createEnforcer(createRun{ctx: ctx, run: run}, spec, bridge, &pending)
	}, func(err error) error {
		return errors.Join(err, p.rollbackEgress(ctx, s, pending.started))
	})
}

func (p *Provider) prepareEgress(ctx context.Context, spec provider.Spec) error {
	if err := p.validateSpawnEgress(spec); err != nil {
		return err
	}
	if p.waitReady == nil {
		return provider.ErrEnforcerUnavailable
	}
	if err := p.checkLocalDaemon(ctx); err != nil {
		return unsupportedEgress(err)
	}
	if err := p.requireIsolatedMode(ctx); err != nil {
		return err
	}
	if err := p.prepare(ctx, spec); err != nil {
		return err
	}
	return p.ensureImage(ctx, spec.Egress.Image, spec.LocalImagesOnly)
}

func (p *Provider) validateSpawnEgress(spec provider.Spec) error {
	if _, err := p.sidecarUser(); err != nil {
		return unsupportedEgress(err)
	}
	if err := p.validateEgressSpecPath(spec); err != nil {
		return unsupportedEgress(err)
	}
	s := scope{pool: spec.Pool, session: spec.Session}
	if err := p.requireEventsLease(s); err != nil {
		return err
	}
	if err := p.validateEventsSocket(s, spec.Egress.EventsSocket); err != nil {
		return unsupportedEgress(err)
	}
	return nil
}

func (p *Provider) requireIsolatedMode(ctx context.Context) error {
	raw, err := p.docker.Run(ctx, "version", "--format", "{{.Server.Version}}")
	if err != nil {
		return err
	}
	major, _, _ := strings.Cut(strings.TrimSpace(string(raw)), ".")
	n, err := strconv.Atoi(major)
	if err != nil || n < isolationMajor {
		return isolationUnsupported(nil)
	}
	return nil
}

func isolationUnsupported(err error) error {
	return unsupportedEgress(errors.Join(
		fmt.Errorf(
			"isolated IPv4 gateway mode requires Docker Engine %d.0 or later",
			isolationMajor,
		),
		err,
	))
}

type pendingEgress struct {
	started bool
	network netInfo
	sidecar string
}

type createRun struct{ ctx, run context.Context }

func (p *Provider) createEnforcer(
	r createRun, spec provider.Spec, bridge netInfo, pending *pendingEgress,
) error {
	s := scope{pool: spec.Pool, session: spec.Session}
	if pending.network.ID == "" {
		n, err := p.createIsolatedNetwork(r, spec)
		if err != nil {
			return err
		}
		pending.network = n
	}
	plan, err := p.makeEgressPlan(r.ctx, s, pending.network, bridge)
	if err != nil {
		return err
	}
	if err := p.writeEgressConfig(spec, plan); err != nil {
		return err
	}
	if pending.sidecar == "" {
		pending.sidecar, err = p.createSidecar(r, spec, pending.network.ID)
		if err != nil {
			return err
		}
	}
	_, err = p.step(
		r.ctx,
		r.run,
		[]string{kindNetwork, verbConnect, "--", bridge.ID, pending.sidecar},
	)
	return err
}

func (p *Provider) createSidecar(
	r createRun,
	spec provider.Spec,
	networkID string,
) (string, error) {
	root, err := p.poolRoot(spec.Pool)
	if err != nil {
		return "", err
	}
	args, err := p.sidecarCreateArgs(spec, networkID, root)
	if err != nil {
		return "", err
	}
	out, err := p.step(r.ctx, r.run, args)
	if err != nil {
		return "", err
	}
	return parseID(out)
}

func (p *Provider) createIsolatedNetwork(r createRun, spec provider.Spec) (netInfo, error) {
	root, err := p.poolRoot(spec.Pool)
	if err != nil {
		return netInfo{}, err
	}
	out, err := p.step(r.ctx, r.run, networkCreateArgs(spec, root))
	if dockerReports(err, "gateway mode") || dockerReports(err, optGateway) {
		return netInfo{}, isolationUnsupported(err)
	}
	if err != nil {
		return netInfo{}, mapCreateError(err)
	}
	uid, err := parseID(out)
	if err != nil {
		return netInfo{}, err
	}
	n, err := p.inspectSessionNet(r.ctx, uid, scope{pool: spec.Pool, session: spec.Session}, true)
	if errors.Is(err, errIsolationOptions) {
		return netInfo{}, isolationUnsupported(err)
	}
	return n, err
}

func (p *Provider) makeEgressPlan(
	ctx context.Context, s scope, network, bridge netInfo,
) (egressConfigPlan, error) {
	own, err := network.ipv4Subnet(true)
	if err != nil {
		return egressConfigPlan{}, err
	}
	outbound, err := bridge.subnet()
	if err != nil {
		return egressConfigPlan{}, err
	}
	others, err := p.otherSessionSubnets(ctx, s)
	return egressConfigPlan{session: own, other: others, bridge: outbound}, err
}

func (p *Provider) otherSessionSubnets(ctx context.Context, s scope) ([]subnet, error) {
	found, err := p.find(ctx, kinds[1:], scope{pool: s.pool})
	if err != nil {
		return nil, err
	}
	var result []subnet
	for _, r := range found {
		id := r.Labels[provider.LabelSession]
		if id == s.session || !session.OwnsID(s.pool, id) {
			continue
		}
		enforced := r.Labels[enforcedLabel] == egressEnabled
		n, err := p.inspectSessionNet(ctx, r.UID, scope{pool: s.pool, session: id}, enforced)
		if err != nil {
			return nil, err
		}
		other, err := n.ipv4Subnet(enforced)
		if err != nil {
			return nil, err
		}
		result = append(result, other)
	}
	return result, nil
}

func (p *Provider) rollbackEgress(ctx context.Context, s scope, started bool) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.bound)
	defer cancel()
	if !started {
		return p.releaseUnusedBridge(ctx, s.pool)
	}
	if err := p.sweepUntilQuiet(ctx, s, kinds); err != nil {
		return fmt.Errorf(
			"rollback of session %s: %w",
			s.session,
			errors.Join(ErrReclaimIncomplete, err),
		)
	}
	return errors.Join(p.removeEgressConfig(s, true), p.releaseUnusedBridge(ctx, s.pool))
}
