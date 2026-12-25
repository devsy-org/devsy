package docker

import (
	"context"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/docker/docker/api/types/container"
)

const customLimitFlags = "--memory 2147483648 --memory-swap 2147483648 --pids-limit 512 --cpus 1.234567891"

func customWorkspaceLimits() poolconfig.ResourceLimits {
	return poolconfig.ResourceLimits{MemoryBytes: 2 << 30, Pids: 512, NanoCPUs: 1_234_567_891}
}

func (s *ProviderSuite) TestSpawnWorkspaceLimitsAreLast() {
	spec := s.spec()
	spec.Limits = customWorkspaceLimits()
	s.Require().NoError(s.p.Spawn(s.T().Context(), spec))
	s.assertFinalWorkspaceLimitFlags(customLimitFlags)
}

func (s *ProviderSuite) TestSpawnDefaultsPreventUnlimitedWorkspace() {
	s.Require().NoError(s.p.Spawn(s.T().Context(), s.spec()))
	s.assertFinalWorkspaceLimitFlags(
		"--memory 4294967296 --memory-swap 4294967296 --pids-limit 1024 --cpus 2",
	)
}

func (s *ProviderSuite) TestSpawnRefusesInvalidWorkspaceLimits() {
	for _, limits := range []poolconfig.ResourceLimits{
		{Pids: -1}, {MemoryBytes: 6<<20 - 1}, {NanoCPUs: 9_999_999},
	} {
		spec := s.spec()
		spec.Limits = limits
		s.ErrorIs(s.p.Spawn(s.T().Context(), spec), errWorkspaceLimits)
		s.Empty(s.d.commands())
	}
}

func (s *ProviderSuite) TestEnforcedWorkspaceLimitsSurviveDeferredCreation() {
	spec := s.policyTestSpec()
	spec.Limits = customWorkspaceLimits()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().
		NoError(s.secondEgressProvider().Start(ctx, spec.Pool, spec.Session, provider.StartOptions{
			Policy: func(context.Context, provider.PolicyVerdict) error { return nil },
		}))
	s.assertFinalWorkspaceLimitFlags(customLimitFlags)
	sidecar := s.createArgsForRole(provider.RoleSidecar)
	probe := s.createArgsForRole(provider.RoleProbe)
	for flag, want := range map[string]string{flagMemory: "64m", flagPidsLimit: "64", flagCPUs: "0.5"} {
		s.Equal([]string{want}, createValues(sidecar, flag))
		s.Empty(createValues(probe, flag))
	}
	s.Empty(createValues(sidecar, flagMemorySwap))
	s.Empty(createValues(probe, flagMemorySwap))
}

func (s *ProviderSuite) TestInvalidPersistedWorkspaceLimitsRefuseCreation() {
	for _, label := range []string{
		"", "invalid", "2147483648,0,2", "2147483648,512,2suffix",
		"6291455,512,10000000", "6291456,512,9999999",
	} {
		_, err := decodeWorkspaceLimits(map[string]string{workspaceLimitsLabel: label})
		s.ErrorIs(err, errWorkspaceLimits)
	}
}

func (s *ProviderSuite) TestStartRejectsBadWorkspaceLabelBeforeSidecarStarts() {
	for _, label := range []string{"malformed", "2147483648,4097,10000000"} {
		s.Run(label, func() {
			s.SetupTest()
			spec := s.policyTestSpec()
			ctx := s.T().Context()
			s.Require().NoError(s.p.Spawn(ctx, spec))
			name := resourcePrefix + spec.Session
			network, ok := s.d.named(kindNetwork, name)
			s.Require().True(ok)
			s.d.relabel(network.id, workspaceLimitsLabel, label)
			before := len(s.d.commands())

			s.ErrorIs(s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions), errWorkspaceLimits)
			s.assertNoWorkspaceCreate(spec.Session)
			sidecar, ok := s.d.named(kindSidecar, name+"-sidecar")
			s.Require().True(ok)
			s.Zero(sidecar.began)
			for _, args := range s.d.commands()[before:] {
				s.NotEqual([]string{nounContainer, verbStart, "--", sidecar.id}, args)
			}
		})
	}
}

func (s *ProviderSuite) TestStartRefusesWorkspaceWithMismatchedLimits() {
	cases := []struct {
		field  string
		mutate func(*container.HostConfig)
	}{
		{"Memory", func(h *container.HostConfig) { h.Memory = 0 }},
		{"MemorySwap", func(h *container.HostConfig) { h.MemorySwap = -1 }},
		{"PidsLimit", func(h *container.HostConfig) { h.PidsLimit = nil }},
		{"NanoCpus", func(h *container.HostConfig) { h.NanoCPUs = 0 }},
	}
	for _, tc := range cases {
		s.Run(tc.field, func() {
			s.SetupTest()
			spec := s.policyTestSpec()
			spec.Limits = customWorkspaceLimits()
			ctx := s.T().Context()
			s.Require().NoError(s.p.Spawn(ctx, spec))
			s.d.probeInspect = func(in *container.InspectResponse) { tc.mutate(in.HostConfig) }
			var verdicts []provider.PolicyVerdict
			err := s.p.Start(ctx, spec.Pool, spec.Session, capturePolicy(&verdicts))
			s.ErrorIs(err, provider.ErrPolicyFailed)
			s.Equal([]provider.PolicyVerdict{{
				Result: provider.PolicyFailed, Violations: []string{tc.field},
			}}, verdicts)
			s.False(s.d.workspaceState(spec.Pool, spec.Session).Running)
		})
	}
}

func (s *ProviderSuite) assertFinalWorkspaceLimitFlags(flags string) {
	s.T().Helper()
	args := s.createArgsForRole(provider.RoleWorkspace)
	want := strings.Fields(flags)
	end := slices.Index(args, "--")
	s.Require().GreaterOrEqual(end, len(want))
	s.Equal(want, args[end-len(want):end])
}

func (s *ProviderSuite) createArgsForRole(role string) []string {
	s.T().Helper()
	for _, args := range s.d.commands() {
		if slices.Contains(args, provider.LabelRole+"="+role) {
			return args
		}
	}
	s.Require().FailNow("missing container create", role)
	return nil
}
