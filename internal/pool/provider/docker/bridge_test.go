package docker

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *ProviderSuite) TestOutboundBridgeNameCannotBeASessionNetworkName() {
	for _, pool := range []string{"a", "p-pool", "p-pool-abcdefghij", strings.Repeat("a", 32)} {
		name, ok := strings.CutPrefix(bridgeName(pool), resourcePrefix)
		s.True(ok)
		s.False(session.ValidID(name), "%s would also name a session network", name)
	}
}

func (s *ProviderSuite) TestEnsureBridgeRejectsSquattersAndMisnamedNetworks() {
	ctx := s.T().Context()
	for _, tc := range []struct {
		name string
		pool string
	}{
		{bridgeName("a"), ""},
		{bridgeName("a"), "b"},
		{"different-name", "a"},
	} {
		s.Run(tc.name+"/"+tc.pool, func() {
			d := &daemon{}
			var labels map[string]string
			if tc.pool != "" {
				labels = map[string]string{provider.LabelShared: tc.pool}
			}
			id := d.add(kindNetwork, tc.name, labels)
			d.objs[0].icc = iccDisabled
			p := fast(d)
			_, err := p.ensureBridge(ctx, "a")
			s.Require().ErrorContains(err, "refusing outbound bridge")
			s.True(d.has(id))
			for _, call := range d.commands() {
				s.Contains([]string{"ls", verbInspect}, call[1])
			}
		})
	}
}

func (s *ProviderSuite) TestReleaseBridgeRejectsWrongPoolLabel() {
	id := s.d.add(kindNetwork, bridgeName("a"), map[string]string{provider.LabelShared: "b"})
	s.d.objs[0].icc = iccDisabled
	s.ErrorContains(s.p.releaseBridge(s.T().Context(), "a"), "refusing outbound bridge")
	s.True(s.d.has(id))
}

func (s *ProviderSuite) TestEnsureBridgeVerifiesTheWinnerOfACreateRace() {
	for _, owner := range []string{"a", "b"} {
		s.Run(owner, func() {
			d := &daemon{}
			d.before = func(args []string) {
				if args[0] == kindNetwork && args[1] == verbCreate {
					d.add(
						kindNetwork,
						bridgeName("a"),
						map[string]string{
							provider.LabelShared: owner,
							provider.LabelRoot:   testRootFor("a"),
						},
					)
					d.objs[0].icc = iccDisabled
				}
			}
			got, err := fast(d).ensureBridge(s.T().Context(), "a")
			if owner == "a" {
				s.Require().NoError(err)
				s.Equal(simulatedSubnet, got.prefix.String())
			} else {
				s.Require().ErrorContains(err, "refusing outbound bridge")
			}
			s.Equal(1, d.count())
		})
	}
}

func (s *ProviderSuite) TestEnsureBridgeMapsCapacityFailures() {
	ce := &CommandError{
		Stderr: "all predefined address pools have been fully subnetted",
		Err:    errInjected,
	}
	p := fast(runnerFunc(func(args []string) (string, error) {
		if args[1] == verbCreate {
			return "", ce
		}
		return "", nil
	}))
	_, err := p.ensureBridge(s.T().Context(), "a")
	s.ErrorIs(err, ErrNoAddressSpace)
	s.ErrorIs(err, errInjected)
}

func (s *ProviderSuite) TestASquatterOfTheBridgeNameDoesNotBlockReclaim() {
	id, err := session.NewID("a")
	s.Require().NoError(err)
	ws := s.d.add(kindWorkspace, "ws-"+id, labelsFor("a", id))
	net := s.d.add(kindNetwork, "net-"+id, labelsFor("a", id))
	squatter := s.d.add(kindNetwork, bridgeName("a"), nil)
	s.d.objs[len(s.d.objs)-1].icc = iccDisabled

	s.Require().NoError(s.p.Reclaim(s.T().Context(), "a", id))
	s.False(s.d.has(ws))
	s.False(s.d.has(net))
	s.True(s.d.has(squatter), "the squatter is left alone")
	s.ErrorContains(s.p.ReleaseShared(s.T().Context(), "a"), "refusing outbound bridge")
}

func (s *ProviderSuite) TestReleaseBridgeReportsOtherRemoveErrors() {
	ctx := s.T().Context()
	_, err := s.p.ensureBridge(ctx, "a")
	s.Require().NoError(err)
	s.d.rmErr = errInjected
	s.ErrorIs(s.p.releaseBridge(ctx, "a"), errInjected)
	s.Equal(1, s.d.count())
}

func (s *ProviderSuite) TestASidecarOnlyPoolKeepsTheBridge() {
	ctx := s.T().Context()
	_, err := s.p.ensureBridge(ctx, "a")
	s.Require().NoError(err)
	labels := labelsFor("a", "")
	labels[provider.LabelRole] = provider.RoleSidecar
	s.d.add(kindWorkspace, "sidecar-only", labels)

	s.Require().NoError(s.p.ReleaseShared(ctx, "a"))
	_, err = s.p.findBridge(ctx, "a")
	s.Require().NoError(err)
	s.Equal(2, s.d.count(), "bridge and sidecar both remain")
}

func (s *ProviderSuite) TestReleaseSharedWaitsForTheSamePoolOnly() {
	ctx := s.T().Context()
	unlock, err := s.p.lockBridge(ctx, "a")
	s.Require().NoError(err)
	defer unlock()
	s.NoError(within(func() error { return s.p.ReleaseShared(ctx, "b") }))
	short, cancel := context.WithTimeout(ctx, 20*time.Millisecond)
	defer cancel()
	s.ErrorIs(s.p.ReleaseShared(short, "a"), context.DeadlineExceeded)
}

func (s *ProviderSuite) TestActiveEndpointsAtEachReleaseLevel() {
	ctx := s.T().Context()
	first := s.sessionID("a")
	ws, _ := s.spawnLike("a", first)
	bridge := s.createTestBridge()
	s.startUnlabelledEndpoint(bridge)
	s.ErrorIs(s.p.releaseBridge(ctx, "a"), provider.ErrSharedInUse)

	var output bytes.Buffer
	old := slog.Default()
	slog.SetDefault(
		slog.New(slog.NewTextHandler(&output, &slog.HandlerOptions{Level: slog.LevelDebug})),
	)
	defer slog.SetDefault(old)
	s.Require().NoError(s.p.Reclaim(ctx, "a", first))
	s.False(s.d.has(ws))
	s.Require().NoError(s.p.ReleaseShared(ctx, "a"))
	s.True(s.d.has(bridge))
	s.Contains(output.String(), "level=DEBUG")
	s.Contains(output.String(), "pool=a")
	s.NotContains(output.String(), bridge)
	s.NotContains(output.String(), "has active endpoints")
}

func (s *ProviderSuite) TestReclaimNeverTriesToRemoveABridgeWithAnotherPoolContainer() {
	ctx := s.T().Context()
	first, second := s.sessionID("a"), s.sessionID("a")
	ws, _ := s.spawnLike("a", first)
	stillHere, _ := s.spawnLike("a", second)
	bridge := s.createTestBridge()
	s.Require().NoError(s.p.Reclaim(ctx, "a", first))
	s.False(s.d.has(ws))
	s.True(s.d.has(stillHere))
	s.True(s.d.has(bridge))
	s.NotContains(s.d.commands(), []string{kindNetwork, "rm", "--", bridge})
}

func (s *ProviderSuite) TestWithBridgeReEnsuresOnceWhenTheBridgeVanishes() {
	for _, tc := range []struct {
		name      string
		vanishes  int
		wantError bool
	}{
		{"recovers", 1, false},
		{"stops after one retry", 2, true},
	} {
		s.Run(tc.name, func() {
			ctx := s.T().Context()
			var ids []string
			missing := &CommandError{Err: errInjected, Stderr: "network is not found"}
			err := s.p.withBridge(ctx, "a", func(bridge netInfo) error {
				ids = append(ids, bridge.ID)
				if len(ids) > tc.vanishes {
					return nil
				}
				_, rmErr := s.d.Run(ctx, kindNetwork, "rm", "--", bridge.ID)
				s.Require().NoError(rmErr)
				return missing
			})
			if tc.wantError {
				s.ErrorIs(err, missing)
			} else {
				s.NoError(err)
			}
			s.Require().Len(ids, 2)
			s.NotEqual(ids[0], ids[1])
		})
	}
}

func (s *ProviderSuite) TestWithBridgeDoesNotRetryOtherErrors() {
	used := 0
	err := s.p.withBridge(s.T().Context(), "a", func(netInfo) error {
		used++
		return &CommandError{Err: errInjected, Stderr: "container is not found"}
	})
	s.ErrorIs(err, errInjected)
	s.Equal(1, used)
}

func (s *ProviderSuite) TestBridgeLockDirectoryAndValidation() {
	ctx := s.T().Context()
	dir := filepath.Join(s.T().TempDir(), "locks")
	p := newLocked(s.d, WithLockDir(dir))
	s.ErrorIs(p.ReleaseShared(ctx, "../a"), provider.ErrInvalidPool)
	s.NoDirExists(dir)
	s.Require().NoError(p.ReleaseShared(ctx, "a"))
	s.FileExists(filepath.Join(dir, "pool-a.lock"))
	info, err := os.Stat(dir)
	s.Require().NoError(err)
	if runtime.GOOS != goosWindows {
		s.Equal(os.FileMode(0o700), info.Mode().Perm())
		wide := filepath.Join(s.T().TempDir(), "wide")
		s.Require().NoError(os.Mkdir(wide, 0o750))
		weak := newLocked(s.d, WithLockDir(wide))
		s.ErrorContains(weak.ReleaseShared(ctx, "a"), "private directory with mode 0700")
	}
}

func (s *ProviderSuite) TestBridgeLockFileMode() {
	if runtime.GOOS == goosWindows {
		s.T().Skip("POSIX modes")
	}
	dir := filepath.Join(s.T().TempDir(), "locks")
	s.Require().NoError(newLocked(s.d, WithLockDir(dir)).ReleaseShared(s.T().Context(), "a"))
	info, err := os.Stat(filepath.Join(dir, "pool-a.lock"))
	s.Require().NoError(err)
	s.Equal(os.FileMode(0o600), info.Mode().Perm())
}

func (s *ProviderSuite) TestALockDirectoryThatIsASymlinkIsRefused() {
	if runtime.GOOS == goosWindows {
		s.T().Skip("symlinks need privileges")
	}
	root := s.T().TempDir()
	s.Require().NoError(os.Mkdir(filepath.Join(root, "real"), 0o700))
	s.Require().NoError(os.Symlink(filepath.Join(root, "real"), filepath.Join(root, "link")))
	p := newLocked(s.d, WithLockDir(filepath.Join(root, "link")))
	s.ErrorContains(p.ReleaseShared(s.T().Context(), "a"), "private directory")
}

func (s *ProviderSuite) TestAFailedFileLockReleasesTheInProcessLock() {
	if runtime.GOOS == goosWindows {
		s.T().Skip("POSIX modes")
	}
	ctx := s.T().Context()
	wide := filepath.Join(s.T().TempDir(), "wide")
	s.Require().NoError(os.Mkdir(wide, 0o750))
	p := newLocked(s.d, WithLockDir(wide))
	_, err := p.lockBridge(ctx, "a")
	s.Require().Error(err)
	wait, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	unlock, err := p.bridgeLocks.lock(wait, "a")
	s.Require().NoError(err)
	unlock()
}

func (s *ProviderSuite) TestWithBridgeDoesNotRetryOnceTheContextIsDone() {
	ctx, cancel := context.WithCancel(s.T().Context())
	defer cancel()
	used, commands := 0, 0
	err := s.p.withBridge(ctx, "a", func(netInfo) error {
		used++
		cancel()
		commands = len(s.d.commands())
		return &CommandError{Err: errInjected, Stderr: "network is not found"}
	})
	s.ErrorIs(err, context.Canceled)
	s.Equal(1, used)
	s.Len(s.d.commands(), commands)
}

func (s *ProviderSuite) TestReclaimWaitsForFileLockBeforeRemovingAnything() {
	ctx := s.T().Context()
	id := s.sessionID("a")
	ws, net := s.spawnLike("a", id)
	dir := filepath.Join(s.T().TempDir(), "locks")
	a, b := newLocked(s.d, WithLockDir(dir)), newLocked(s.d, WithLockDir(dir))
	unlock, err := a.lockBridge(ctx, "a")
	s.Require().NoError(err)
	defer unlock()
	wait, cancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer cancel()
	err = b.Reclaim(wait, "a", id)
	s.ErrorIs(err, context.DeadlineExceeded)
	s.ErrorIs(err, provider.ErrOwnershipUnverified)
	s.True(s.d.has(ws))
	s.True(s.d.has(net))
}

func (s *ProviderSuite) createTestBridge() string {
	const pool = "a"
	s.T().Helper()
	ctx := s.T().Context()
	_, err := s.p.ensureBridge(ctx, pool)
	s.Require().NoError(err)
	n, err := s.p.findBridge(ctx, pool)
	s.Require().NoError(err)
	s.Require().NotEmpty(n.ID)
	return n.ID
}

func (s *ProviderSuite) startUnlabelledEndpoint(bridge string) {
	s.T().Helper()
	ctx := s.T().Context()
	id, err := s.d.Run(ctx, nounContainer, verbCreate, "--name", "endpoint",
		"--network", bridge, flagPullNever, "--", testImage)
	s.Require().NoError(err)
	_, err = s.d.Run(ctx, nounContainer, verbStart, "--", strings.TrimSpace(string(id)))
	s.Require().NoError(err)
}
