package docker

import (
	"bytes"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/pkg/pool/provider"
)

func (s *ProviderSuite) TestExitedEnforcerCannotRestartWithAChangedAddress() {
	ctx, spec := s.T().Context(), s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session))
	enforcer, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.Require().True(ok)
	for i, o := range s.d.objs {
		if o.id == enforcer.id {
			// The simulator gives every new start a different address.
			s.d.objs[i].exited = true
		}
	}
	before := len(s.d.commands())
	err := s.p.Start(ctx, spec.Pool, spec.Session)
	s.ErrorIs(err, provider.ErrEnforcerUnavailable)
	s.ErrorContains(err, "reclaim the session")
	for _, args := range s.d.commands()[before:] {
		s.NotEqual(verbStart, args[1])
	}
	s.assertNetworksAndConfigRemain(spec)
}

func (s *ProviderSuite) TestStartRejectsMismatchedInspectedSidecarID() {
	ctx, spec := s.T().Context(), s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	s.Require().NoError(s.p.Spawn(ctx, spec))
	enforcer, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.Require().True(ok)
	s.p.docker = runnerFunc(func(args []string) (string, error) {
		raw, err := s.d.Run(ctx, args...)
		if slices.Equal(args, []string{nounContainer, verbInspect, "--", enforcer.id}) {
			raw = bytes.Replace(raw, []byte(enforcer.id), []byte(strings.Repeat("a", idLength)), 1)
		}
		return string(raw), err
	})
	err := s.p.Start(ctx, spec.Pool, spec.Session)
	s.ErrorContains(err, "sidecar inspect identity does not match")
	s.assertNetworksAndConfigRemain(spec)
}
