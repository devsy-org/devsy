package docker

import (
	"context"
	"encoding/json"
	"errors"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/pool/probe"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/docker/docker/api/types/container"
)

func (s *ProviderSuite) TestEnforcedStartRequiresRecorderBeforeDocker() {
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	before := s.d.commands()
	s.ErrorIs(
		s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{}),
		provider.ErrPolicyRecorderRequired,
	)
	s.Equal(before, s.d.commands())
}

func (s *ProviderSuite) TestPolicyIsRecordedOnceBeforeWorkspaceStarts() {
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	var calls int
	opts := provider.StartOptions{Policy: func(_ context.Context, v provider.PolicyVerdict) error {
		calls++
		s.Equal(provider.PolicyVerdict{Result: provider.PolicyOK}, v)
		s.True(s.workspaceExists(spec.Session))
		s.False(s.d.workspaceState(spec.Pool, spec.Session).Running)
		s.assertNoProbe(spec.Session)
		return nil
	}}
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, opts))
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, opts))
	s.Equal(1, calls)
	s.True(s.d.workspaceState(spec.Pool, spec.Session).Running)
	s.assertSharedProbeArgs()
}

func (s *ProviderSuite) TestEnforcedStartOverridesImageProxyVariants() {
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.d.workspaceImageEnv = []string{
		"Http_Proxy=http://first.test:9", "Http_Proxy=http://repeat.test:9",
		"HtTpS_PrOxY=http://image.test:9", "HTTPS_PROXY=http://canonical.test:9",
	}
	s.Require().NoError(s.p.Spawn(ctx, spec))
	var verdicts []provider.PolicyVerdict
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, provider.StartOptions{
		Policy: func(_ context.Context, v provider.PolicyVerdict) error {
			verdicts = append(verdicts, v)
			return nil
		},
	}))
	s.Equal([]provider.PolicyVerdict{{Result: provider.PolicyOK}}, verdicts)
	ws, ok := s.d.named(kindWorkspace, resourcePrefix+spec.Session+"-workspace")
	s.Require().True(ok)
	s.Equal(simulatedImageID(spec.Image), ws.image)
	s.True(s.d.workspaceState(spec.Pool, spec.Session).Running)
}

func (s *ProviderSuite) TestWorkspaceStartFailureRecordsFailedPolicyAfterRollback() {
	auditErr := errors.New("audit unavailable")
	for _, tc := range []struct {
		name string
		err  error
	}{
		{name: "recorded"},
		{name: "recorder error", err: auditErr},
	} {
		s.Run(tc.name, func() {
			s.SetupTest()
			spec := s.policyTestSpec()
			ctx := s.T().Context()
			s.Require().NoError(s.p.Spawn(ctx, spec))
			s.p.docker = failingWorkspaceStart{s.d, spec.Session}
			var recorded []provider.PolicyVerdict
			opts := provider.StartOptions{
				Policy: func(_ context.Context, v provider.PolicyVerdict) error {
					recorded = append(recorded, v)
					if v.Result == provider.PolicyFailed {
						s.assertNetworksAndConfigRemain(spec)
						return tc.err
					}
					return nil
				},
			}
			err := s.p.Start(ctx, spec.Pool, spec.Session, opts)
			s.ErrorIs(err, errInjected)
			if tc.err != nil {
				s.ErrorIs(err, tc.err)
			}
			s.Equal(workspaceStartVerdicts(), recorded)
			s.False(s.d.workspaceState(spec.Pool, spec.Session).Running)
		})
	}
}

func (s *ProviderSuite) TestCancelAfterRecordingPolicyStillRecordsStartFailure() {
	spec := s.policyTestSpec()
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	var recorded []provider.PolicyVerdict
	opts := provider.StartOptions{
		Policy: func(auditCtx context.Context, v provider.PolicyVerdict) error {
			recorded = append(recorded, v)
			if v.Result == provider.PolicyOK {
				cancel()
				return nil
			}
			s.NoError(auditCtx.Err())
			deadline, ok := auditCtx.Deadline()
			s.True(ok)
			s.WithinDuration(time.Now().Add(s.p.bound), deadline, time.Second)
			s.assertNetworksAndConfigRemain(spec)
			return nil
		},
	}
	s.ErrorIs(s.p.Start(ctx, spec.Pool, spec.Session, opts), context.Canceled)
	s.Equal(workspaceStartVerdicts(), recorded)
	s.False(s.d.workspaceState(spec.Pool, spec.Session).Running)
}

func workspaceStartVerdicts() []provider.PolicyVerdict {
	return []provider.PolicyVerdict{
		{Result: provider.PolicyOK},
		{Result: provider.PolicyFailed, Violations: []string{"workspace_start"}},
	}
}

func (s *ProviderSuite) TestDockerDesktopPolicyIsUnverified() {
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.d.operatingSystem = "Docker Desktop"
	s.Require().NoError(s.p.Spawn(ctx, spec))
	var got provider.PolicyVerdict
	opts := provider.StartOptions{Policy: func(_ context.Context, v provider.PolicyVerdict) error {
		got = v
		return nil
	}}
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, opts))
	s.Equal(provider.PolicyVerdict{Result: provider.PolicyUnverified}, got)
}

func (s *ProviderSuite) TestWorkspacePolicyChangesAfterInitialRecord() {
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	var recorded []provider.PolicyVerdict
	s.d.probeInspect = func(in *container.InspectResponse) {
		if len(recorded) != 0 {
			in.HostConfig.Privileged = true
		}
	}
	opts := provider.StartOptions{Policy: func(_ context.Context, v provider.PolicyVerdict) error {
		recorded = append(recorded, v)
		return nil
	}}
	s.ErrorIs(s.p.Start(ctx, spec.Pool, spec.Session, opts), provider.ErrPolicyFailed)
	s.Equal([]provider.PolicyVerdict{
		{Result: provider.PolicyOK},
		{Result: provider.PolicyFailed, Violations: []string{privilegedField}},
	}, recorded)
	s.True(s.workspaceExists(spec.Session))
	s.False(s.d.workspaceState(spec.Pool, spec.Session).Running)
}

func (s *ProviderSuite) TestFailedProbeDoesNotCreateWorkspace() {
	for name, tt := range map[string]struct {
		run     func(context.Context) (provider.ExecResult, error)
		field   string
		wantErr error
		record  bool
	}{
		"leak": {run: func(context.Context) (provider.ExecResult, error) {
			out := strings.Replace(probeOK, `"direct_tcp_v4","result":"blocked"`, `"direct_tcp_v4","result":"reached"`, 1)
			return provider.ExecResult{Stdout: []byte(out)}, nil
		}, field: probe.DirectTCPv4, wantErr: provider.ErrPolicyFailed, record: true},
		"timeout": {run: func(ctx context.Context) (provider.ExecResult, error) {
			deadline, ok := ctx.Deadline()
			s.True(ok)
			s.InDelta(20*time.Second, time.Until(deadline), float64(time.Second))
			return provider.ExecResult{}, context.DeadlineExceeded
		}, wantErr: provider.ErrPolicyFailed, record: true},
		"daemon error": {run: func(context.Context) (provider.ExecResult, error) {
			return provider.ExecResult{}, errInjected
		}, wantErr: provider.ErrPolicyFailed, record: true},
		"refusal": {run: func(context.Context) (provider.ExecResult, error) {
			return provider.ExecResult{}, provider.ErrPoolRoot
		}, wantErr: probe.ErrRefused},
	} {
		s.Run(name, func() {
			s.SetupTest()
			spec := s.policyTestSpec()
			ctx := s.T().Context()
			s.Require().NoError(s.p.Spawn(ctx, spec))
			s.d.probeRun = tt.run
			var recorded []provider.PolicyVerdict
			opts := provider.StartOptions{
				Policy: func(_ context.Context, v provider.PolicyVerdict) error {
					recorded = append(recorded, v)
					return nil
				},
			}
			s.ErrorIs(s.p.Start(ctx, spec.Pool, spec.Session, opts), tt.wantErr)
			if tt.record {
				want := provider.PolicyVerdict{Result: provider.PolicyFailed}
				if tt.field != "" {
					want.Violations = []string{tt.field}
				}
				s.Equal([]provider.PolicyVerdict{want}, recorded)
			} else {
				s.Empty(recorded)
			}
			s.assertNoWorkspaceCreate(spec.Session)
			s.assertProbeRemoved(spec)
		})
	}
}

func (s *ProviderSuite) TestProbeCreateErrorAfterCommitRemovesOnlyProbe() {
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.d.before = func(args []string) {
		if slices.Contains(args, provider.LabelRole+"="+kindProbe) {
			s.d.loose = true
			s.d.failAt = len(s.d.commands())
			s.d.failApplied = true
		}
	}
	var recorded []provider.PolicyVerdict
	opts := provider.StartOptions{Policy: func(_ context.Context, v provider.PolicyVerdict) error {
		recorded = append(recorded, v)
		return nil
	}}
	s.ErrorIs(s.p.Start(ctx, spec.Pool, spec.Session, opts), provider.ErrPolicyFailed)
	s.Equal([]provider.PolicyVerdict{{Result: provider.PolicyFailed}}, recorded)
	s.assertNoWorkspaceCreate(spec.Session)
	s.assertNoProbe(spec.Session)
	_, exists := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.True(exists)
}

func (s *ProviderSuite) TestCanceledProbeIsRemoved() {
	spec := s.policyTestSpec()
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	opts := provider.StartOptions{Policy: func(context.Context, provider.PolicyVerdict) error {
		s.Fail("canceled probe must not record a verdict")
		return nil
	}}
	s.d.probeRun = func(context.Context) (provider.ExecResult, error) {
		cancel()
		return provider.ExecResult{}, context.Canceled
	}
	s.ErrorIs(s.p.Start(ctx, spec.Pool, spec.Session, opts), context.Canceled)
	s.assertNoWorkspaceCreate(spec.Session)
	s.assertProbeRemoved(spec)
}

func (s *ProviderSuite) TestPolicyRechecksNetworkAfterProbe() {
	for _, tc := range []struct {
		name string
		edit func(*netInfo)
	}{
		{"ID", func(n *netInfo) { n.ID = strings.Repeat("f", idLength) }},
		{"network name", func(n *netInfo) { n.Name += "-changed" }},
		{"network driver", func(n *netInfo) { n.Driver = "overlay" }},
		{"internal flag", func(n *netInfo) { n.Internal = false }},
		{"scope", func(n *netInfo) { n.Scope = "global" }},
		{"attachable flag", func(n *netInfo) { n.Attach = true }},
		{"ingress flag", func(n *netInfo) { n.Ingress = true }},
		{"config-only flag", func(n *netInfo) { n.CfgOnly = true }},
		{"config source", func(n *netInfo) { n.CfgFrom.Network = "other-config" }},
		{"IPv6 flag", func(n *netInfo) { n.IPv6 = true }},
		{"options", func(n *netInfo) { n.Options[optGateway] = "nat" }},
		{"labels", func(n *netInfo) { n.Labels["test.drift"] = "changed" }},
		{"attached container", func(n *netInfo) {
			n.Containers = map[string]netEndpoint{strings.Repeat("e", idLength): {Name: "intruder"}}
		}},
		{"subnet", func(n *netInfo) { n.IPAM.Config[0].Subnet = "172.30.0.0/24" }},
		{"IPv4 gateway", func(n *netInfo) {
			config := &n.IPAM.Config[0]
			config.Gateway = netip.MustParsePrefix(config.Subnet).Addr().Next().String()
		}},
	} {
		s.Run(tc.name, func() { s.assertNetworkDriftAfterProbe(tc.edit) })
	}
}

func (s *ProviderSuite) assertNetworkDriftAfterProbe(edit func(*netInfo)) {
	s.T().Helper()
	s.SetupTest()
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	scoped := scope{pool: spec.Pool, session: spec.Session}
	n, err := s.p.startNetwork(ctx, scoped)
	s.Require().NoError(err)
	inspect := []string{kindNetwork, verbInspect, flagFormat, inspectJSONFormat, "--", n.ID}
	s.d.probeRun = func(context.Context) (provider.ExecResult, error) {
		s.afterPolicyCommand(func(_ context.Context, args []string, out []byte) ([]byte, error) {
			if !slices.Equal(args, inspect) {
				return out, nil
			}
			current, err := parseNetwork(out)
			s.Require().NoError(err)
			edit(&current)
			s.NotEqual(n, current)
			return json.Marshal(current)
		})
		return provider.ExecResult{Stdout: []byte(probeOK)}, nil
	}
	var verdicts []provider.PolicyVerdict
	s.ErrorIs(
		s.p.Start(ctx, spec.Pool, spec.Session, capturePolicy(&verdicts)),
		provider.ErrPolicyFailed,
	)
	s.Equal(
		[]provider.PolicyVerdict{
			{Result: provider.PolicyFailed, Violations: []string{networkIdentityField}},
		},
		verdicts,
	)
	s.assertNoWorkspaceCreate(spec.Session)
	s.assertProbeRemoved(spec)
	s.Equal(workspacePolicyError{[]string{networkIdentityField}}, s.p.recheckWorkspaceNetwork(
		ctx, spec, workspaceNetwork{id: n.ID, info: n},
	))
}

func (s *ProviderSuite) TestInvalidWorkspaceCannotStart() {
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.d.probeInspect = func(in *container.InspectResponse) { in.HostConfig.Privileged = true }
	var verdicts []provider.PolicyVerdict
	s.ErrorIs(
		s.p.Start(ctx, spec.Pool, spec.Session, capturePolicy(&verdicts)),
		provider.ErrPolicyFailed,
	)
	s.Equal(
		[]provider.PolicyVerdict{
			{Result: provider.PolicyFailed, Violations: []string{privilegedField}},
		},
		verdicts,
	)
	s.True(s.workspaceExists(spec.Session))
	s.False(s.d.workspaceState(spec.Pool, spec.Session).Running)
	s.assertProbeRemoved(spec)
}

func (s *ProviderSuite) TestRecorderErrorLeavesWorkspaceStoppedAndRetryRefused() {
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	opts := provider.StartOptions{Policy: func(context.Context, provider.PolicyVerdict) error {
		return errInjected
	}}
	s.ErrorIs(s.p.Start(ctx, spec.Pool, spec.Session, opts), errInjected)
	s.True(s.workspaceExists(spec.Session))
	s.False(s.d.workspaceState(spec.Pool, spec.Session).Running)
	before := len(s.d.commands())
	s.ErrorIs(
		s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions),
		provider.ErrEnforcerUnavailable,
	)
	for _, args := range s.d.commands()[before:] {
		s.NotContains([]string{verbCreate, verbStart}, args[1])
	}
	s.assertProbeRemoved(spec)
}

func (s *ProviderSuite) TestReclaimRemovesLeftoverProbe() {
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	n, err := s.p.startNetwork(ctx, scope{pool: spec.Pool, session: spec.Session})
	s.Require().NoError(err)
	root, err := s.p.poolRoot(spec.Pool)
	s.Require().NoError(err)
	args, err := egressContainerCreateArgs(
		spec,
		workspaceNetwork{id: n.ID},
		root,
		egressProcess{role: kindProbe},
	)
	s.Require().NoError(err)
	id, err := s.p.createEgressContainer(ctx, args)
	s.Require().NoError(err)
	found, err := s.p.List(ctx, spec.Pool)
	s.Require().NoError(err)
	i := slices.IndexFunc(found, func(r provider.Resource) bool { return r.UID == id })
	s.Require().NotEqual(-1, i)
	s.Equal(kindProbe, found[i].Kind)
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.False(s.d.has(id))
}

func (s *ProviderSuite) assertSharedProbeArgs() {
	s.T().Helper()
	var probeArgs, workspace []string
	for _, args := range s.d.commands() {
		switch {
		case slices.Contains(args, provider.LabelRole+"="+kindProbe):
			probeArgs = args
		case slices.Contains(args, provider.LabelRole+"="+kindWorkspace):
			workspace = args
		}
	}
	s.Require().NotEmpty(probeArgs)
	s.Require().NotEmpty(workspace)
	for _, flag := range []string{flagNetwork, "--cap-drop", flagSecurityOpt, flagEnv} {
		s.NotEmpty(createValues(probeArgs, flag))
		s.Equal(createValues(workspace, flag), createValues(probeArgs, flag), flag)
	}
	s.Contains(probeArgs, sidecarBinary)
	s.Contains(probeArgs, probe.CommandName)
}

func (s *ProviderSuite) assertNoProbe(session string) {
	s.T().Helper()
	_, exists := s.d.named(kindProbe, resourcePrefix+session+"-probe")
	s.False(exists)
}

func (s *ProviderSuite) assertProbeRemoved(spec provider.Spec) {
	s.T().Helper()
	s.assertNoProbe(spec.Session)
	var id string
	for _, args := range s.d.commands() {
		switch {
		case len(args) == 4 && slices.Equal(args[:3], []string{nounContainer, verbStart, "--"}):
			id = args[3]
		case len(args) == 6 && slices.Equal(args, []string{nounContainer, "rm", flagForce, flagVolumes, "--", id}):
			return
		}
	}
	s.Fail("did not remove the probe container")
}

func (s *ProviderSuite) policyTestSpec() provider.Spec {
	s.T().Helper()
	s.p.waitReady = readyImmediately
	return s.readyEgressSpec()
}
