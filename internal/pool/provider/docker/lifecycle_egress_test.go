package docker

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/egress/sidecar"
	"github.com/devsy-org/devsy/internal/pool/provider"
)

func (s *ProviderSuite) TestEnforcedLifecycleStartsSidecarBeforeWorkspace() {
	spec := s.readyEgressSpec()
	ctx := s.T().Context()
	var readyCalls int
	s.p.waitReady = func(_ context.Context, id string) error {
		s.Equal(spec.Session, id)
		sidecar, ok := s.d.named(kindSidecar, resourcePrefix+id+"-sidecar")
		s.True(ok)
		s.NotZero(sidecar.began)
		if readyCalls == 0 {
			s.False(s.workspaceExists(id))
		}
		readyCalls++
		return nil
	}
	s.Require().NoError(s.p.Spawn(ctx, spec))
	sidecar, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.Require().True(ok)
	s.Zero(sidecar.began)
	s.NotEmpty(sidecar.network)
	s.NotEmpty(sidecar.outbound)
	s.False(s.workspaceExists(spec.Session))
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions))
	first := s.d.inventory()
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions))
	s.Equal(first, s.d.inventory())
	s.True(s.workspaceExists(spec.Session))
	s.assertRuntimeProxy(sidecar.network)
}

func (s *ProviderSuite) assertRuntimeProxy(networkID string) {
	s.T().Helper()
	d := s.d
	d.mu.Lock()
	n, ok := d.find(kindNetwork, networkID)
	d.mu.Unlock()
	s.Require().True(ok)
	addr := netip.MustParsePrefix(n.subnet).Addr().Next().Next()
	want := "HTTPS_PROXY=http://" + addr.String() + ":3128"
	for _, args := range d.commands() {
		if args[0] == nounContainer && args[1] == verbCreate &&
			slices.Contains(
				args,
				enforcedLabel+"=true",
			) && !slices.Contains(args, sidecarRoleLabel) {
			s.Contains(args, want)
			return
		}
	}
	s.Fail("enforced workspace was not created")
}

func (s *ProviderSuite) workspaceExists(id string) bool {
	_, ok := s.d.named(kindWorkspace, resourcePrefix+id+"-workspace")
	return ok
}

func (s *ProviderSuite) TestEnforcedStartFailsClosedAndLeavesReclaimableState() {
	spec, ch := s.readyEgressChannelSpec()
	ctx := s.T().Context()
	s.p.waitReady = func(context.Context, string) error { return errInjected }
	s.Require().NoError(s.p.Spawn(ctx, spec))
	err := s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
	s.ErrorIs(err, provider.ErrEnforcerUnavailable)
	s.ErrorIs(err, errInjected)
	s.ErrorContains(err, "sidecar did not become ready")
	s.ErrorContains(err, "a native Linux Docker daemon is required")
	s.assertNoWorkspaceCreate(spec.Session)
	s.assertNetworksAndConfigRemain(spec)
	s.Require().NoError(ch.Close())
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.Zero(s.d.count())
	s.NoDirExists(filepath.Dir(spec.Egress.EventsSocket))
	s.NoFileExists(s.p.configPath(scope{pool: spec.Pool, session: spec.Session}))
}

func (s *ProviderSuite) TestEnforcedStartNamesAProtocolMismatch() {
	spec, ch := s.readyEgressChannelSpec()
	ctx := s.T().Context()
	s.p.waitReady = func(context.Context, string) error {
		return &channel.MismatchError{Sidecar: 1}
	}
	s.Require().NoError(s.p.Spawn(ctx, spec))
	err := s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
	s.ErrorIs(err, provider.ErrEnforcerUnavailable)
	s.ErrorIs(err, channel.ErrProtocolMismatch)
	s.ErrorContains(err, "sidecar and pool protocol versions differ")
	s.ErrorContains(err, "version is 1 but this pool speaks version 2")
	s.NotContains(err.Error(), "native Linux Docker daemon")
	s.assertNoWorkspaceCreate(spec.Session)
	s.Require().NoError(ch.Close())
	s.Require().NoError(s.p.Reclaim(ctx, spec.Pool, spec.Session))
	s.Zero(s.d.count())
}

func (s *ProviderSuite) assertNoWorkspaceCreate(id string) {
	s.T().Helper()
	for _, args := range s.d.commands() {
		if args[0] == nounContainer && args[1] == verbCreate {
			s.NotContains(args, resourcePrefix+id+"-workspace")
		}
	}
}

func (s *ProviderSuite) assertNetworksAndConfigRemain(spec provider.Spec) {
	s.T().Helper()
	resources := s.d.inventory()
	s.Len(resources, 2)
	for _, r := range resources {
		s.Equal(kindNetwork, r.Kind)
	}
	s.FileExists(s.p.configPath(scope{pool: spec.Pool, session: spec.Session}))
}

func (s *ProviderSuite) TestFailureToStartWorkspaceRemovesBothContainers() {
	spec := s.readyEgressSpec()
	ctx := s.T().Context()
	s.p.waitReady = readyImmediately
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.p.docker = failingWorkspaceStart{s.d, spec.Session}
	s.ErrorIs(s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions), errInjected)
	s.assertNetworksAndConfigRemain(spec)
}

func (s *ProviderSuite) TestSpawnRetriesWhenVerifiedBridgeDisappearsDuringConnect() {
	spec := s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	var firstID string
	s.d.before = func(args []string) {
		if args[1] == verbConnect && firstID == "" {
			firstID = args[3]
			_, err := s.d.rm(kindNetwork, []string{"--", firstID})
			s.NoError(err)
		}
	}
	s.Require().NoError(s.p.Spawn(s.T().Context(), spec))
	sidecar, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.Require().True(ok)
	s.NotEmpty(firstID)
	s.NotEqual(firstID, sidecar.outbound)
	s.Equal(3, s.d.count())
}

func (s *ProviderSuite) TestStartRestoresAnExternallyRemovedBridge() {
	spec := s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	old, err := s.p.findBridge(ctx, spec.Pool)
	s.Require().NoError(err)
	_, err = s.d.Run(ctx, kindNetwork, "rm", "--", old.ID)
	s.Require().NoError(err)
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions))
	replacement, err := s.p.findBridge(ctx, spec.Pool)
	s.Require().NoError(err)
	s.NotEqual(old.ID, replacement.ID)
	scoped := scope{pool: spec.Pool, session: spec.Session}
	cfg, err := sidecar.Load(s.p.configPath(scoped))
	s.Require().NoError(err)
	sub, err := replacement.subnet()
	s.Require().NoError(err)
	s.Contains(cfg.AlwaysDeny, sub.prefix.String())
}

func (s *ProviderSuite) TestSiblingGatewayModeDoesNotTrustNetworkOptionAlone() {
	spec := s.readyEgressSpec()
	ctx := s.T().Context()
	s.p.waitReady = readyImmediately
	s.Require().NoError(s.p.Spawn(ctx, spec))
	sibling := scope{pool: spec.Pool, session: s.sessionID(spec.Pool)}
	subnets, err := s.p.otherSessionSubnets(ctx, sibling)
	s.Require().NoError(err)
	s.Len(subnets, 1)
	n, ok := s.d.named(kindNetwork, resourcePrefix+spec.Session)
	s.Require().True(ok)
	s.d.relabel(n.id, enforcedLabel, "false")
	_, err = s.p.otherSessionSubnets(ctx, sibling)
	s.ErrorContains(err, "session network has unexpected options")
}

func (s *ProviderSuite) TestSpawnRollsBackAConnectFailure() {
	spec := s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	s.p.docker = interceptRunner{s.d, func(args []string) error {
		if args[1] == verbConnect {
			return errInjected
		}
		return nil
	}}
	s.ErrorIs(s.p.Spawn(s.T().Context(), spec), errInjected)
	s.Zero(s.d.count())
	s.NoFileExists(s.p.configPath(scope{pool: spec.Pool, session: spec.Session}))
	s.FileExists(spec.Egress.EventsSocket)
}

func (s *ProviderSuite) TestEnforcedSpawnPreservesRollbackSweepFailure() {
	spec := s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	sweepErr := errors.New("injected rollback removal failure")
	s.d.rmErr = sweepErr
	s.p.docker = interceptRunner{s.d, func(args []string) error {
		if args[1] == verbConnect {
			return errInjected
		}
		return nil
	}}
	err := s.p.Spawn(s.T().Context(), spec)
	s.ErrorIs(err, errInjected)
	s.ErrorIs(err, sweepErr)
	s.ErrorIs(err, ErrReclaimIncomplete)
	s.NotZero(s.d.count())
}

func (s *ProviderSuite) TestEnforcedSpawnRequiresLocalDaemon() {
	const unixSocket = "unix:///var/run/docker.sock"
	for _, tc := range []struct {
		name, host, contextHost string
		local                   bool
	}{
		{name: "TCP", host: "tcp://example.test:2376"},
		{name: "SSH", host: "ssh://example.test"},
		{name: "named pipe", host: "npipe:////./pipe/docker_engine"},
		{name: "relative Unix socket", host: "unix://docker.sock"},
		{name: "remote context overrides local host", host: unixSocket, contextHost: "tcp://example.test:2376"},
		{name: "local Unix socket", host: unixSocket, local: true},
		{name: "local context", contextHost: unixSocket, local: true},
	} {
		s.Run(tc.name, func() {
			s.SetupTest()
			s.assertEnforcedSpawnForDaemon(tc.host, tc.contextHost, tc.local)
		})
	}
}

func (s *ProviderSuite) assertEnforcedSpawnForDaemon(host, contextHost string, local bool) {
	t := s.T()
	t.Helper()
	t.Setenv("DOCKER_HOST", host)
	t.Setenv("DOCKER_CONTEXT", "")
	if contextHost != "" {
		t.Setenv("DOCKER_CONTEXT", "test-context")
		s.p.docker = runnerFunc(func(args []string) (string, error) {
			if args[0] == "context" {
				return contextHost + "\n", nil
			}
			raw, err := s.d.Run(t.Context(), args...)
			return string(raw), err
		})
	}
	spec := s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	err := s.p.Spawn(t.Context(), spec)
	if local {
		s.Require().NoError(err)
		s.Len(s.d.inventory(), 3)
		return
	}
	s.ErrorIs(err, provider.ErrEgressUnsupported)
	s.ErrorContains(err, "requires a local Docker daemon with a Unix socket")
	s.Empty(s.d.commands(), "remote refusal must precede any daemon resource operation")
	s.Zero(s.d.count())
	s.NoFileExists(s.p.configPath(scope{pool: spec.Pool, session: spec.Session}))
}

func (s *ProviderSuite) TestEnforcedSpawnRejectsOldOrUnsupportedDaemons() {
	for _, tc := range []struct{ name, version string }{{"old", "27.5.1"}, {"rejects option", "28.0.0"}} {
		s.Run(tc.name, func() {
			spec := s.readyEgressSpec()
			s.p.waitReady = readyImmediately
			s.p.docker = versionRunner{s.d, tc.version}
			err := s.p.Spawn(s.T().Context(), spec)
			s.ErrorIs(err, provider.ErrEgressUnsupported)
			s.ErrorContains(err, "Docker Engine 28.0 or later")
			s.Zero(s.d.count())
			if tc.name == "old" {
				for _, args := range s.d.commands() {
					s.NotEqual(verbCreate, args[1], "old daemon must not create resources")
				}
			}
		})
	}
}

type versionRunner struct {
	Runner
	version string
}

func (r versionRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	switch {
	case args[0] == "version":
		return []byte(r.version), nil
	case args[0] == kindNetwork && args[1] == verbCreate && slices.Contains(args, optGateway+"="+isolated):
		return nil, &CommandError{Err: errInjected, Stderr: "invalid gateway mode"}
	default:
		return r.Runner.Run(ctx, args...)
	}
}

type interceptRunner struct {
	Runner
	before func([]string) error
}

func (r interceptRunner) Run(ctx context.Context, args ...string) ([]byte, error) {
	if err := r.before(args); err != nil {
		return nil, err
	}
	return r.Runner.Run(ctx, args...)
}

func readyImmediately(context.Context, string) error { return nil }

func (s *ProviderSuite) TestReleaseSharedCannotRaceAnEnforcedSpawn() {
	spec := s.readyEgressSpec()
	s.Require().
		Contains(networkCreateArgs(spec, testRoot), "com.docker.network.bridge.gateway_mode_ipv4=isolated")
	s.p.waitReady = readyImmediately
	enter, release := s.pauseSidecarCreate()
	defer release()
	spawned := make(chan error, 1)
	go func() { spawned <- s.p.Spawn(s.T().Context(), spec) }()
	s.awaitPausedSpawn(enter, spawned)
	other := s.secondEgressProvider()
	ctx, cancel := context.WithTimeout(s.T().Context(), 50*time.Millisecond)
	defer cancel()
	s.ErrorIs(other.ReleaseShared(ctx, spec.Pool), context.DeadlineExceeded)
	release()
	select {
	case err := <-spawned:
		s.Require().NoError(err)
	case <-time.After(5 * time.Second):
		s.Require().FailNow("Spawn did not finish after release")
	}
	s.Require().NoError(other.ReleaseShared(s.T().Context(), spec.Pool))
	s.Equal(3, s.d.count(), "the stopped sidecar must protect the bridge")
}

func (s *ProviderSuite) awaitPausedSpawn(enter <-chan struct{}, spawned <-chan error) {
	s.T().Helper()
	select {
	case <-enter:
	case err := <-spawned:
		s.Require().FailNow("Spawn finished before creating the sidecar", "%v", err)
	case <-time.After(5 * time.Second):
		s.Require().FailNow("Spawn did not reach sidecar creation")
	}
}

func (s *ProviderSuite) pauseSidecarCreate() (<-chan struct{}, func()) {
	return s.pauseDocker(func(args []string) bool {
		return args[0] == nounContainer && args[1] == verbCreate &&
			slices.Contains(args, sidecarRoleLabel)
	})
}

func (s *ProviderSuite) pauseDocker(match func([]string) bool) (<-chan struct{}, func()) {
	enter, release := make(chan struct{}), make(chan struct{})
	open := sync.OnceFunc(func() { close(release) })
	s.T().Cleanup(open)
	s.d.before = func(args []string) {
		if match(args) {
			close(enter)
			<-release
		}
	}
	return enter, open
}

func (s *ProviderSuite) TestReleaseSharedCannotRaceAnEnforcedStart() {
	spec := s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	enforcer, ok := s.d.named(kindSidecar, resourcePrefix+spec.Session+"-sidecar")
	s.Require().True(ok)
	enter, release := s.pauseDocker(func(args []string) bool {
		return slices.Equal(args, []string{nounContainer, verbStart, "--", enforcer.id})
	})
	started := make(chan error, 1)
	go func() { started <- s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions) }()
	<-enter
	other := s.secondEgressProvider()
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	s.ErrorIs(other.ReleaseShared(wait, spec.Pool), context.DeadlineExceeded)
	release()
	s.Require().NoError(<-started)
	s.Require().NoError(other.ReleaseShared(ctx, spec.Pool))
	s.True(s.d.has(enforcer.outbound))
}

func (s *ProviderSuite) secondEgressProvider() *Provider {
	p := fast(s.d)
	p.lockDir, p.stateDir = s.p.lockDir, s.p.stateDir
	p.egressIdentity = s.p.egressIdentity
	p.waitReady = readyImmediately
	return p
}

func (s *ProviderSuite) TestConcurrentEnforcedSpawnAndReclaimPreserveSiblingState() {
	spec, ch := s.readyEgressChannelSpec()
	s.p.waitReady = readyImmediately
	sibling := s.readyEgressSibling(spec)
	ctx, cancel := context.WithTimeout(s.T().Context(), 5*time.Second)
	defer cancel()
	s.Require().NoError(s.p.Spawn(ctx, sibling))
	siblingPath := s.p.configPath(scope{pool: sibling.Pool, session: sibling.Session})
	before, err := os.ReadFile(filepath.Clean(siblingPath))
	s.Require().NoError(err)
	enter, release := s.pauseSidecarCreate()
	spawned, reclaimed := make(chan error, 1), make(chan error, 1)
	go func() { spawned <- s.p.Spawn(ctx, spec) }()
	<-enter
	go func() { reclaimed <- s.p.Reclaim(ctx, spec.Pool, spec.Session) }()
	other := s.secondEgressProvider()
	retired := s.sessionID(spec.Pool)
	retiredPath := filepath.Join(s.p.stateDir, "pool-"+spec.Pool, retired)
	s.Require().NoError(os.Mkdir(retiredPath, 0o700))
	checked := make(chan error, 1)
	go func() { checked <- other.Reclaim(ctx, spec.Pool, retired) }()
	release()
	s.Require().NoError(<-spawned)
	s.Require().NoError(<-reclaimed)
	s.Require().NoError(<-checked)
	s.Require().NoError(ch.Close())
	s.Require().NoError(other.Reclaim(ctx, spec.Pool, spec.Session))
	s.NoDirExists(filepath.Dir(spec.Egress.EventsSocket))
	s.NoFileExists(s.p.configPath(scope{pool: spec.Pool, session: spec.Session}))
	s.NoDirExists(retiredPath)
	s.FileExists(sibling.Egress.EventsSocket)
	after, err := os.ReadFile(filepath.Clean(siblingPath))
	s.Require().NoError(err)
	s.Equal(before, after)
	s.Equal(3, s.d.count())
}

func (s *ProviderSuite) readyEgressSibling(spec provider.Spec) provider.Spec {
	s.T().Helper()
	rules := *spec.Egress
	spec.Egress = &rules
	spec.Session = s.sessionID(spec.Pool)
	s.openReadyTestChannel(&spec)
	return spec
}

func (s *ProviderSuite) TestStartUnlocksBridgeWhileWaitingForReadiness() {
	spec := s.readyEgressSpec()
	other := s.secondEgressProvider()
	s.p.waitReady = func(ctx context.Context, _ string) error {
		ctx, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		return other.ReleaseShared(ctx, spec.Pool)
	}
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions))
}

func (s *ProviderSuite) TestStartDoesNotRunAnEnforcedWorkspaceWithoutItsSidecar() {
	spec := s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	ctx := s.T().Context()
	s.Require().NoError(s.p.Spawn(ctx, spec))
	s.Require().NoError(s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions))
	objs, err := s.p.List(ctx, spec.Pool)
	s.Require().NoError(err)
	for _, o := range objs {
		if o.Kind == kindSidecar {
			s.Require().NoError(s.p.Delete(ctx, spec.Pool, o))
		}
	}
	s.ErrorIs(
		s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions),
		provider.ErrEnforcerUnavailable,
	)
}
