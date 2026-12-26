package docker

import (
	"context"
	"encoding/json"
	"os"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/provider"
)

const inspectJSONFormat = "{{json .}}"

func (s *ProviderSuite) afterPolicyCommand(
	edit func(context.Context, []string, []byte) ([]byte, error),
) {
	s.p.docker = policyTestRunner{s.d, edit}
}

type policyTestRunner struct {
	*daemon
	after func(context.Context, []string, []byte) ([]byte, error)
}

func (r policyTestRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	out, err := r.daemon.Run(ctx, args...)
	if err != nil {
		return out, err
	}
	return r.after(ctx, args, out)
}

func (s *ProviderSuite) TestRunningEnforcerWithoutConfigStillRequiresRecorder() {
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	sidecar, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.Require().True(ok)
	_, err := s.d.Run(ctx, nounContainer, verbStart, "--", sidecar.id)
	s.Require().NoError(err)
	scoped := scope{pool: spec.Pool, session: spec.Session}
	s.Require().NoError(os.Remove(s.p.configPath(scoped)))
	opts := provider.StartOptions{}
	s.Require().NoError(s.p.checkPolicyRecorder(scoped, opts))

	before := len(s.d.commands())
	s.NotPanics(func() { err = s.p.Start(ctx, spec.Pool, spec.Session, opts) })
	s.ErrorIs(err, provider.ErrPolicyRecorderRequired)
	s.assertNoContainerCreateOrStart(before)
}

func (s *ProviderSuite) TestProbeCleanupFailureRecordsFailedPolicy() {
	for _, name := range []string{"known ID", "sweep without ID"} {
		s.Run(name, func() { s.assertProbeCleanupFailure(name == "sweep without ID") })
	}
}

func (s *ProviderSuite) assertProbeCleanupFailure(loseID bool) {
	s.T().Helper()
	s.SetupTest()
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.d.rmErr = errInjected
	if loseID {
		s.afterPolicyCommand(func(_ context.Context, args []string, out []byte) ([]byte, error) {
			if isProbeCreate(args) {
				return nil, errInjected
			}
			return out, nil
		})
	}

	var verdicts []provider.PolicyVerdict
	err := s.p.Start(ctx, spec.Pool, spec.Session, capturePolicy(&verdicts))
	s.ErrorIs(err, ErrReclaimIncomplete)
	s.ErrorIs(err, errInjected)
	s.Equal([]provider.PolicyVerdict{{Result: provider.PolicyFailed}}, verdicts)
	s.assertNoWorkspaceCreate(spec.Session)
	probe, ok := s.d.named(kindProbe, resourcePrefix+spec.Session+"-probe")
	s.Require().True(ok, "the probe should remain after a failed removal")
	s.Contains(s.d.commands(), probeRemoveCommand(probe.id))
}

func (s *ProviderSuite) TestCancelDuringProbeCreateAfterCommitRemovesProbe() {
	spec := s.policyTestSpec()
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	var id string
	s.afterPolicyCommand(func(runCtx context.Context, args []string, out []byte) ([]byte, error) {
		if !isProbeCreate(args) {
			return out, nil
		}
		probe, ok := s.d.named(kindProbe, resourcePrefix+spec.Session+"-probe")
		s.Require().True(ok, "Docker must commit the probe before cancellation")
		id = probe.id
		cancel()
		s.NoError(runCtx.Err(), "the in-flight Docker create lost its context")
		return out, runCtx.Err()
	})

	var verdicts []provider.PolicyVerdict
	s.ErrorIs(s.p.Start(ctx, spec.Pool, spec.Session, capturePolicy(&verdicts)), context.Canceled)
	s.Empty(verdicts)
	s.Require().NotEmpty(id)
	s.Contains(s.d.commands(), probeRemoveCommand(id))
	s.False(s.d.has(id))
	s.assertNoWorkspaceCreate(spec.Session)
}

func (s *ProviderSuite) TestStartVerifiedWorkspaceHandlesCancellationAroundReinspect() {
	for _, name := range []string{"before reinspect", "after reinspect"} {
		s.Run(name, func() { s.assertCanceledWorkspaceStart(name == "after reinspect") })
	}
}

func (s *ProviderSuite) assertCanceledWorkspaceStart(cancelOnInspect bool) {
	s.T().Helper()
	s.SetupTest()
	spec := s.policyTestSpec()
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	scoped := scope{pool: spec.Pool, session: spec.Session}
	ws := s.createStoppedVerifiedWorkspace(ctx, scoped, spec)
	inspect := []string{nounContainer, verbInspect, flagFormat, inspectJSONFormat, "--", ws.id}
	if cancelOnInspect {
		s.afterPolicyCommand(func(_ context.Context, args []string, out []byte) ([]byte, error) {
			if slices.Equal(args, inspect) {
				cancel()
			}
			return out, nil
		})
	} else {
		cancel()
	}

	var verdicts []provider.PolicyVerdict
	start := enforcedStart{
		scope: scoped,
		policy: func(auditCtx context.Context, v provider.PolicyVerdict) error {
			s.NoError(auditCtx.Err())
			s.assertNetworksAndConfigRemain(spec)
			verdicts = append(verdicts, v)
			return nil
		},
	}
	before := len(s.d.commands())
	err := s.p.startVerifiedWorkspace(ctx, start, ws)
	s.ErrorIs(err, context.Canceled)
	s.Equal(
		[]provider.PolicyVerdict{
			{Result: provider.PolicyFailed, Violations: []string{"workspace_start"}},
		},
		verdicts,
	)
	calls := s.d.commands()[before:]
	if cancelOnInspect {
		s.Contains(calls, inspect)
	} else {
		s.NotContains(calls, inspect)
	}
	s.assertNoContainerCreateOrStart(before)
	s.False(s.d.has(ws.id))
}

func (s *ProviderSuite) createStoppedVerifiedWorkspace(
	ctx context.Context, scoped scope, spec provider.Spec,
) verifiedWorkspace {
	s.T().Helper()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	sidecar, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.Require().True(ok)
	n, err := s.p.prepareEnforcedStart(ctx, enforcedStart{
		scope: scoped, sidecar: provider.Resource{UID: sidecar.id},
	})
	s.Require().NoError(err)
	ws, err := s.p.createVerifiedWorkspace(ctx, spec, n)
	s.Require().NoError(err)
	return ws
}

func capturePolicy(verdicts *[]provider.PolicyVerdict) provider.StartOptions {
	return provider.StartOptions{Policy: func(_ context.Context, v provider.PolicyVerdict) error {
		*verdicts = append(*verdicts, v)
		return nil
	}}
}

func isProbeCreate(args []string) bool {
	return len(args) >= 2 && slices.Equal(args[:2], []string{nounContainer, verbCreate}) &&
		slices.Contains(args, provider.LabelRole+"="+kindProbe)
}

func probeRemoveCommand(id string) []string {
	return []string{nounContainer, "rm", flagForce, flagVolumes, "--", id}
}

func (s *ProviderSuite) assertNoContainerCreateOrStart(before int) {
	s.T().Helper()
	for _, args := range s.d.commands()[before:] {
		if args[0] == nounContainer {
			s.NotContains(
				[]string{verbCreate, verbStart},
				args[1],
				"unexpected Docker command: %v",
				args,
			)
		}
	}
}

func malformedImageIDs() map[string]string {
	hash := strings.Repeat("a", idLength)
	return map[string]string{
		"empty": "", "no hash": "sha256:", "short hash": "sha256:abcd",
		"uppercase hash": "sha256:" + strings.ToUpper(hash), "no prefix": hash,
		"newline garbage": "sha256:" + hash + "\ngarbage",
		"extra text":      "sha256:" + hash + " extra",
	}
}

func (s *ProviderSuite) TestMalformedWorkspaceImageIDIsRefused() {
	for name, imageID := range malformedImageIDs() {
		s.Run(name, func() { s.assertMalformedWorkspaceImageID(imageID) })
	}
}

func (s *ProviderSuite) assertMalformedWorkspaceImageID(imageID string) {
	s.T().Helper()
	s.SetupTest()
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	n, err := s.p.startNetwork(ctx, scope{pool: spec.Pool, session: spec.Session})
	s.Require().NoError(err)
	s.afterPolicyCommand(func(_ context.Context, args []string, out []byte) ([]byte, error) {
		if isFormattedImageInspect(args) && args[3] == "{{.Id}}" {
			return []byte(imageID), nil
		}
		return out, nil
	})
	before := len(s.d.commands())
	_, err = s.p.createVerifiedWorkspace(ctx, spec, workspaceNetwork{id: n.ID, info: n})
	s.Equal(workspacePolicyError{[]string{"Image"}}, err)
	s.assertNoContainerCreateOrStart(before)
}

func (s *ProviderSuite) TestMalformedProbeImageIDIsRefused() {
	for name, imageID := range malformedImageIDs() {
		s.Run(name, func() { s.assertMalformedProbeImageID(imageID) })
	}
}

func (s *ProviderSuite) assertMalformedProbeImageID(imageID string) {
	s.T().Helper()
	s.SetupTest()
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	sidecar, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.Require().True(ok)
	inspect := []string{nounContainer, verbInspect, flagFormat, inspectJSONFormat, "--", sidecar.id}
	s.afterPolicyCommand(func(_ context.Context, args []string, out []byte) ([]byte, error) {
		if !slices.Equal(args, inspect) {
			return out, nil
		}
		var state map[string]json.RawMessage
		s.Require().NoError(json.Unmarshal(out, &state))
		raw, err := json.Marshal(imageID)
		s.Require().NoError(err)
		state["Image"] = raw
		return json.Marshal(state)
	})
	before := len(s.d.commands())
	var verdicts []provider.PolicyVerdict
	s.ErrorIs(
		s.p.Start(ctx, spec.Pool, spec.Session, capturePolicy(&verdicts)),
		provider.ErrInvalidImage,
	)
	s.Empty(verdicts)
	s.assertNoWorkspaceCreate(spec.Session)
	for _, args := range s.d.commands()[before:] {
		s.False(isProbeCreate(args), "unexpected probe create: %v", args)
	}
}

func (s *ProviderSuite) TestNetworkAttachmentsAreLimitedToTheSidecar() {
	for _, foreign := range []bool{false, true} {
		name := "sidecar only"
		if foreign {
			name = "foreign container attached after the sidecar starts"
		}
		s.Run(name, func() { s.assertNetworkAttachments(foreign) })
	}
}

func (s *ProviderSuite) assertNetworkAttachments(foreign bool) {
	s.T().Helper()
	s.SetupTest()
	spec := s.policyTestSpec()
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	sidecar, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.Require().True(ok)
	n, err := s.p.startNetwork(ctx, scope{pool: spec.Pool, session: spec.Session})
	s.Require().NoError(err)
	inspect := []string{kindNetwork, verbInspect, flagFormat, inspectJSONFormat, "--", n.ID}
	sidecarName := resourcePrefix + spec.Session + "-sidecar"
	s.afterPolicyCommand(func(_ context.Context, args []string, out []byte) ([]byte, error) {
		// Docker lists an endpoint only once its container is running.
		if started, _ := s.d.named(kindSidecar, sidecarName); !slices.Equal(args, inspect) ||
			started.began == 0 {
			return out, nil
		}
		current, err := parseNetwork(out)
		s.Require().NoError(err)
		current.Containers = map[string]netEndpoint{sidecar.id: {Name: "sidecar"}}
		if foreign {
			current.Containers[strings.Repeat("e", idLength)] = netEndpoint{Name: "intruder"}
		}
		return json.Marshal(current)
	})
	var verdicts []provider.PolicyVerdict
	err = s.p.Start(ctx, spec.Pool, spec.Session, capturePolicy(&verdicts))
	if !foreign {
		s.Require().NoError(err)
		s.Equal([]provider.PolicyVerdict{{Result: provider.PolicyOK}}, verdicts)
		return
	}
	s.ErrorIs(err, provider.ErrPolicyFailed)
	s.Equal(
		[]provider.PolicyVerdict{
			{Result: provider.PolicyFailed, Violations: []string{networkIdentityField}},
		},
		verdicts,
	)
	s.assertNoWorkspaceCreate(spec.Session)
	s.assertProbeRemoved(spec)
}
