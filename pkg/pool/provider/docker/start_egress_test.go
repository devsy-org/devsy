package docker

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/pkg/pool/provider"
)

func (s *ProviderSuite) TestStartVerifiesRunningSidecarNetworkSet() {
	for _, tc := range []struct {
		name           string
		alreadyRunning bool
		alter          endpointEdit
	}{
		{name: "expected set", alreadyRunning: true},
		{name: "extra network on running sidecar", alreadyRunning: true, alter: addForeignEndpoint},
		{name: "extra network after start", alter: addForeignEndpoint},
		{name: "missing session network", alreadyRunning: true, alter: removeSessionEndpoint},
		{name: "foreign name with session ID", alreadyRunning: true, alter: renameSessionEndpoint},
	} {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.assertStartWithSidecarNetworks(tc.alreadyRunning, tc.alter)
		})
	}
}

type endpointEdit func(map[string]containerEndpoint, string)

func addForeignEndpoint(nets map[string]containerEndpoint, _ string) {
	nets["foreign-network"] = containerEndpoint{NetworkID: strings.Repeat("f", idLength)}
}

func removeSessionEndpoint(nets map[string]containerEndpoint, name string) {
	delete(nets, name)
}

func renameSessionEndpoint(nets map[string]containerEndpoint, name string) {
	nets["foreign-network"] = nets[name]
	delete(nets, name)
}

func (s *ProviderSuite) assertStartWithSidecarNetworks(alreadyRunning bool, alter endpointEdit) {
	s.T().Helper()
	ctx, spec := s.T().Context(), s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	s.Require().NoError(s.p.Spawn(ctx, spec))
	name := resourcePrefix + spec.Session
	enforcer, ok := s.d.named(kindSidecar, name+"-sidecar")
	s.Require().True(ok)
	if alreadyRunning {
		_, err := s.d.Run(ctx, nounContainer, verbStart, "--", enforcer.id)
		s.Require().NoError(err)
	}
	if alter != nil {
		s.p.docker = s.editedSidecarInspect(enforcer.id, name, alter)
	}
	before := len(s.d.commands())
	err := s.p.Start(ctx, spec.Pool, spec.Session)
	if alter == nil {
		s.Require().NoError(err)
		s.True(s.workspaceExists(spec.Session))
		return
	}
	s.Require().ErrorIs(err, provider.ErrEnforcerUnavailable)
	s.NotContains(err.Error(), "foreign-network")
	s.NotContains(err.Error(), strings.Repeat("f", idLength))
	s.assertNoWorkspaceCreate(spec.Session)
	for _, args := range s.d.commands()[before:] {
		if args[0] == nounContainer && args[1] == verbStart {
			s.Equal([]string{nounContainer, verbStart, "--", enforcer.id}, args)
		}
	}
	s.False(s.workspaceExists(spec.Session))
}

func (s *ProviderSuite) editedSidecarInspect(id, name string, alter endpointEdit) Runner {
	return runnerFunc(func(args []string) (string, error) {
		raw, err := s.d.Run(s.T().Context(), args...)
		if err != nil || !slices.Equal(args, []string{nounContainer, verbInspect, "--", id}) {
			return string(raw), err
		}
		var states []sidecarState
		s.Require().NoError(json.Unmarshal(raw, &states))
		s.Require().Len(states, 1)
		if states[0].State.Running {
			alter(states[0].NetworkSettings.Networks, name)
		}
		raw, err = json.Marshal(states)
		return string(raw), err
	})
}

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
