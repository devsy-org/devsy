package docker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"

	"github.com/devsy-org/devsy/pkg/pool/probe"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/docker/docker/api/types/container"
)

const networkIdentityField = "NetworkIdentity"

func (p *Provider) verifyAndStart(
	ctx context.Context,
	start enforcedStart,
	network workspaceNetwork,
) error {
	limits, err := decodeWorkspaceLimits(network.info.Labels)
	if err != nil {
		return err
	}
	verdict, err := p.verifyProbe(ctx, start, network)
	if err != nil {
		return recordProbeError(ctx, start.policy, verdict, err)
	}
	if verdict.Result == provider.PolicyFailed {
		return recordPolicy(ctx, start.policy, verdict)
	}
	spec := provider.Spec{
		Pool:    start.scope.pool,
		Session: start.scope.session,
		Image:   start.sidecar.Labels[workspaceImage],
		Limits:  limits,
	}
	workspace, err := p.createVerifiedWorkspace(ctx, spec, network)
	if failure, ok := errors.AsType[workspacePolicyError](err); ok {
		fields := failure.fields
		return recordPolicy(
			ctx,
			start.policy,
			provider.PolicyVerdict{Result: provider.PolicyFailed, Violations: fields},
		)
	}
	if err != nil {
		return err
	}
	if err := recordPolicy(ctx, start.policy, verdict); err != nil {
		return err
	}
	return p.startVerifiedWorkspace(ctx, start, workspace)
}

func (p *Provider) startVerifiedWorkspace(
	ctx context.Context,
	start enforcedStart,
	workspace verifiedWorkspace,
) error {
	if err := ctx.Err(); err != nil {
		return p.recordWorkspaceStartFailure(ctx, start, err)
	}
	fields := p.reinspectWorkspace(ctx, workspace)
	if err := ctx.Err(); err != nil {
		return p.recordWorkspaceStartFailure(ctx, start, err)
	}
	if len(fields) != 0 {
		return errors.Join(policyFailure(fields), p.recordFailedPolicy(ctx, start.policy, fields))
	}
	if err := p.startWorkspace(ctx, start.scope, workspace.id); err != nil {
		return p.recordWorkspaceStartFailure(ctx, start, err)
	}
	return nil
}

func (p *Provider) recordWorkspaceStartFailure(
	ctx context.Context,
	start enforcedStart,
	cause error,
) error {
	err := p.rollbackEnforcedStart(ctx, start.scope, cause)
	return errors.Join(err, p.recordFailedPolicy(ctx, start.policy, []string{"workspace_start"}))
}

func (p *Provider) reinspectWorkspace(ctx context.Context, workspace verifiedWorkspace) []string {
	got, err := p.inspectContainer(ctx, workspace.id)
	if err != nil {
		return []string{"ContainerInspect"}
	}
	return workspaceViolations(got, workspace.policy)
}

func (p *Provider) recordFailedPolicy(
	ctx context.Context,
	record provider.PolicyRecorder,
	fields []string,
) error {
	auditCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.bound)
	defer cancel()
	return record(
		auditCtx,
		provider.PolicyVerdict{Result: provider.PolicyFailed, Violations: fields},
	)
}

func recordProbeError(
	ctx context.Context, record provider.PolicyRecorder, verdict provider.PolicyVerdict, err error,
) error {
	if !errors.Is(err, ErrReclaimIncomplete) || errors.Is(err, probe.ErrRefused) {
		return err
	}
	verdict.Result = provider.PolicyFailed
	return errors.Join(err, recordPolicy(ctx, record, verdict))
}

func recordPolicy(
	ctx context.Context,
	record provider.PolicyRecorder,
	v provider.PolicyVerdict,
) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := record(ctx, v); err != nil {
		return err
	}
	if v.Result == provider.PolicyFailed {
		return policyFailure(v.Violations)
	}
	return nil
}

type workspacePolicyError struct{ fields []string }

func (e workspacePolicyError) Error() string { return policyFailure(e.fields).Error() }
func (e workspacePolicyError) Unwrap() error { return provider.ErrPolicyFailed }

func policyFailure(fields []string) error {
	if len(fields) == 0 {
		return provider.ErrPolicyFailed
	}
	return fmt.Errorf("%w: %s", provider.ErrPolicyFailed, strings.Join(fields, " "))
}

func (p *Provider) createVerifiedWorkspace(
	ctx context.Context, spec provider.Spec, network workspaceNetwork,
) (verifiedWorkspace, error) {
	if err := provider.CheckImage(spec.Image); err != nil {
		return verifiedWorkspace{}, err
	}
	root, err := p.poolRoot(spec.Pool)
	if err != nil {
		return verifiedWorkspace{}, err
	}
	want, err := p.loadWorkspacePolicy(
		ctx,
		workspacePolicy{spec: spec, network: network, root: root},
	)
	if err != nil {
		return verifiedWorkspace{}, err
	}
	spec.Image = want.imageID
	args, err := egressWorkspaceCreateArgs(spec, network, root, want.image.Env)
	if err != nil {
		return verifiedWorkspace{}, err
	}
	if err := p.recheckWorkspaceNetwork(ctx, spec, network); err != nil {
		return verifiedWorkspace{}, err
	}
	id, err := p.createEgressContainer(ctx, args)
	if err != nil {
		return verifiedWorkspace{}, err
	}
	return p.verifyWorkspace(ctx, id, want)
}

func (p *Provider) recheckWorkspaceNetwork(
	ctx context.Context,
	spec provider.Spec,
	network workspaceNetwork,
) error {
	s := scope{pool: spec.Pool, session: spec.Session}
	current, err := p.inspectSessionNet(ctx, network.id, s, true)
	if err != nil || !sameNetworkConfig(current, network.info) ||
		!onlySidecarAttached(current, network.sidecar) {
		return workspacePolicyError{[]string{networkIdentityField}}
	}
	return nil
}

// network.info predates the sidecar start, so attachments are compared apart.
func sameNetworkConfig(a, b netInfo) bool {
	a.Containers, b.Containers = nil, nil
	return reflect.DeepEqual(a, b)
}

// The probe container is already removed here, so only the sidecar may remain.
func onlySidecarAttached(n netInfo, sidecar string) bool {
	for id := range n.Containers {
		if id != sidecar {
			return false
		}
	}
	return true
}

func (p *Provider) createEgressContainer(ctx context.Context, args []string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	run, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.createBound)
	defer cancel()
	raw, err := p.docker.Run(run, args...)
	if err != nil {
		return "", err
	}
	id, err := parseID(raw)
	return id, errors.Join(err, ctx.Err())
}

func (p *Provider) inspectContainer(
	ctx context.Context,
	id string,
) (container.InspectResponse, error) {
	var in container.InspectResponse
	err := p.inspectJSON(
		ctx,
		[]string{nounContainer, "inspect", flagFormat, "{{json .}}", "--", id},
		&in,
	)
	if err == nil && (in.ContainerJSONBase == nil || in.ID != id) {
		err = errors.New("container inspect identity does not match")
	}
	return in, err
}

func (p *Provider) inspectJSON(ctx context.Context, args []string, dst any) error {
	raw, err := p.docker.Run(ctx, args...)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return errors.New("docker inspect returned invalid JSON")
	}
	return nil
}

func (p *Provider) probeHost(ctx context.Context) (probe.Host, error) {
	raw, err := p.docker.Run(ctx, "info", flagFormat, "{{.OperatingSystem}}")
	if err != nil {
		return probe.Host{}, err
	}
	return probe.Host{
		Unverifiable: strings.Contains(strings.ToLower(string(raw)), "docker desktop"),
	}, nil
}
