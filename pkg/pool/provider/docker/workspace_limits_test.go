package docker

import (
	"context"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
	"github.com/devsy-org/devsy/pkg/pool/provider"
)

const customLimitFlags = "--memory 2147483648 --pids-limit 512 --cpus 1.234567891"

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
	s.assertFinalWorkspaceLimitFlags("--memory 4294967296 --pids-limit 1024 --cpus 2")
}

func (s *ProviderSuite) TestSpawnRefusesInvalidWorkspaceLimits() {
	spec := s.spec()
	spec.Limits.Pids = -1
	s.ErrorIs(s.p.Spawn(s.T().Context(), spec), errWorkspaceLimits)
	s.Empty(s.d.commands())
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
	for flag, want := range map[string]string{"--memory": "64m", "--pids-limit": "64", "--cpus": "0.5"} {
		s.Equal([]string{want}, createValues(sidecar, flag))
		s.Empty(createValues(probe, flag))
	}
}

func (s *ProviderSuite) TestInvalidPersistedWorkspaceLimitsRefuseCreation() {
	for _, label := range []string{"", "invalid", "2147483648,0,2", "2147483648,512,2suffix"} {
		_, err := decodeWorkspaceLimits(map[string]string{workspaceLimitsLabel: label})
		s.ErrorIs(err, errWorkspaceLimits)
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
