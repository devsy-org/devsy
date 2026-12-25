package docker

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/provider"
)

func (s *ProviderSuite) TestStartVerifiesRunningSidecarNetworkSet() {
	for _, tc := range []struct {
		name           string
		alreadyRunning bool
		alter          endpointEdit
		alterBridge    bool
	}{
		{name: "expected set", alreadyRunning: true},
		{name: "extra network on running sidecar", alreadyRunning: true, alter: addForeignEndpoint},
		{name: "extra network after start", alter: addForeignEndpoint},
		{name: "missing session network", alreadyRunning: true, alter: removeSessionEndpoint},
		{name: "foreign name with session ID", alreadyRunning: true, alter: renameEndpoint},
		{name: "wrong bridge ID", alreadyRunning: true, alter: replaceEndpointID, alterBridge: true},
		{name: "missing bridge name with bridge ID", alreadyRunning: true, alter: renameEndpoint, alterBridge: true},
		{name: "wrong session ID", alreadyRunning: true, alter: replaceEndpointID},
		{name: "invalid session address", alreadyRunning: true, alter: replaceEndpointAddress},
	} {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.assertStartWithSidecarNetworks(tc.alreadyRunning, tc.alter, tc.alterBridge)
		})
	}
}

func (s *ProviderSuite) TestStartRejectsCreatedSidecarNetworkMismatch() {
	for _, tc := range []struct {
		name  string
		alter endpointEdit
	}{
		{name: "extra network", alter: addForeignEndpoint},
		{name: "missing session endpoint", alter: removeSessionEndpoint},
		{name: "wrong session endpoint ID", alter: replaceEndpointID},
	} {
		s.Run(tc.name, func() {
			s.SetupTest()
			ctx, spec := s.T().Context(), s.readyEgressSpec()
			s.p.waitReady = readyImmediately
			s.Require().NoError(s.p.Spawn(ctx, spec))
			name := resourcePrefix + spec.Session
			enforcer, ok := s.d.named(kindSidecar, name+"-sidecar")
			s.Require().True(ok)
			s.p.docker = s.editedSidecarInspect(enforcer.id, name, "created", tc.alter)
			before := len(s.d.commands())
			err := s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
			s.assertEnforcerUnavailable(err)
			s.assertNoWorkspaceActivity(spec.Session, "", before)
		})
	}
}

func (s *ProviderSuite) TestStartRejectsInvalidEnforcedTopology() {
	for _, tc := range []struct {
		name  string
		alter func(*ProviderSuite, provider.Spec)
	}{
		{name: "unexpected session containers", alter: addUnexpectedSessionContainers},
		{name: "missing session network", alter: removeCreatedSessionNetwork},
		{name: "unverified outbound bridge", alter: relabelCreatedBridge},
		{name: "invalid sibling network", alter: addInvalidSiblingNetwork},
		{name: "unexpected workspace", alter: addUnexpectedWorkspace},
	} {
		s.Run(tc.name, func() {
			s.SetupTest()
			ctx, spec := s.T().Context(), s.readyEgressSpec()
			s.p.waitReady = readyImmediately
			s.Require().NoError(s.p.Spawn(ctx, spec))
			enforcer, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
			s.Require().True(ok)
			tc.alter(s, spec)
			before := len(s.d.commands())
			err := s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
			s.assertEnforcerUnavailable(err)
			s.assertNoWorkspaceActivity(spec.Session, enforcer.id, before)
		})
	}
}

func addUnexpectedSessionContainers(s *ProviderSuite, spec provider.Spec) {
	addUnexpectedWorkspace(s, spec)
	s.d.add(kindWorkspace, "another-workspace", labelsFor(spec.Pool, spec.Session))
}

func removeCreatedSessionNetwork(s *ProviderSuite, spec provider.Spec) {
	net, ok := s.d.named(kindNetwork, resourcePrefix+spec.Session)
	s.Require().True(ok)
	_, err := s.d.Run(s.T().Context(), kindNetwork, "rm", "--", net.id)
	s.Require().NoError(err)
}

func relabelCreatedBridge(s *ProviderSuite, spec provider.Spec) {
	net, ok := s.d.named(kindNetwork, bridgeName(spec.Pool))
	s.Require().True(ok)
	s.d.relabel(net.id, provider.LabelShared, "another-pool")
}

func addInvalidSiblingNetwork(s *ProviderSuite, spec provider.Spec) {
	sibling := s.sessionID(spec.Pool)
	s.d.add(kindNetwork, resourcePrefix+sibling, labelsFor(spec.Pool, sibling))
}

func addUnexpectedWorkspace(s *ProviderSuite, spec provider.Spec) {
	s.d.add(kindWorkspace, foreignEndpointName, labelsFor(spec.Pool, spec.Session))
}

type endpointEdit func(map[string]containerEndpoint, string)

const foreignEndpointName = "foreign-network"

func addForeignEndpoint(nets map[string]containerEndpoint, _ string) {
	replaceEndpointID(nets, foreignEndpointName)
}

func removeSessionEndpoint(nets map[string]containerEndpoint, name string) {
	delete(nets, name)
}

func renameEndpoint(nets map[string]containerEndpoint, name string) {
	nets[foreignEndpointName] = nets[name]
	delete(nets, name)
}

func replaceEndpointID(nets map[string]containerEndpoint, name string) {
	endpoint := nets[name]
	endpoint.NetworkID = strings.Repeat("f", idLength)
	nets[name] = endpoint
}

func replaceEndpointAddress(nets map[string]containerEndpoint, name string) {
	endpoint := nets[name]
	endpoint.IPAddress = "192.0.2.1"
	nets[name] = endpoint
}

func (s *ProviderSuite) assertStartWithSidecarNetworks(
	alreadyRunning bool,
	alter endpointEdit,
	alterBridge bool,
) {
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
	if alterBridge {
		name = bridgeName(spec.Pool)
	}
	if alter != nil {
		s.p.docker = s.editedSidecarInspect(enforcer.id, name, "running", alter)
	}
	before := len(s.d.commands())
	err := s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
	if alter == nil {
		s.Require().NoError(err)
		s.True(s.workspaceExists(spec.Session))
		return
	}
	s.assertEnforcerUnavailable(err)
	s.NotContains(err.Error(), enforcer.outbound)
	s.assertNoWorkspaceActivity(spec.Session, enforcer.id, before)
	s.False(s.workspaceExists(spec.Session))
}

func (s *ProviderSuite) assertEnforcerUnavailable(err error) {
	s.T().Helper()
	s.Require().ErrorIs(err, provider.ErrEnforcerUnavailable)
	s.NotContains(err.Error(), foreignEndpointName)
	s.NotContains(err.Error(), strings.Repeat("f", idLength))
}

func (s *ProviderSuite) assertNoWorkspaceActivity(session, enforcerID string, before int) {
	s.T().Helper()
	s.assertNoWorkspaceCreate(session)
	for _, args := range s.d.commands()[before:] {
		if args[0] == nounContainer && args[1] == verbStart {
			s.Equal([]string{nounContainer, verbStart, "--", enforcerID}, args)
		}
	}
}

func (s *ProviderSuite) editedSidecarInspect(id, name, status string, alter endpointEdit) Runner {
	return runnerFunc(func(args []string) (string, error) {
		raw, err := s.d.Run(s.T().Context(), args...)
		if err != nil || !slices.Equal(args, []string{nounContainer, verbInspect, "--", id}) {
			return string(raw), err
		}
		var states []sidecarState
		s.Require().NoError(json.Unmarshal(raw, &states))
		s.Require().Len(states, 1)
		if states[0].State.Status == status {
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
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions))
	enforcer, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.Require().True(ok)
	for i, o := range s.d.objs {
		if o.id == enforcer.id {
			// The simulator gives every new start a different address.
			s.d.objs[i].exited = true
		}
	}
	before := len(s.d.commands())
	err := s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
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
	err := s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
	s.assertEnforcerUnavailable(err)
	s.ErrorContains(err, "sidecar inspect identity does not match")
	s.assertNetworksAndConfigRemain(spec)
}
