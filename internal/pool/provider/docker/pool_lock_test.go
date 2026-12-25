package docker

import (
	"os"
	"path/filepath"
	"slices"

	"github.com/devsy-org/devsy/internal/pool/egress/channel"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *ProviderSuite) TestProviderWithoutThePoolLockRefusesBeforeAnyDockerCall() {
	ctx := s.T().Context()
	bare := New(s.d, WithStateDir(filepath.Join(shortEgressDir(s.T()), "s")))
	id := s.sessionID("a")
	ws, _ := s.spawnLike("a", id)
	listed := provider.Resource{Kind: kindWorkspace, UID: ws, Labels: labelsFor("a", id)}
	spec := s.spec()
	for _, tc := range []struct {
		name string
		call func() error
	}{
		{"spawn", func() error { return bare.Spawn(ctx, spec) }},
		{"start", func() error { return bare.Start(ctx, "a", id, testStartOptions) }},
		{"reclaim", func() error { return bare.Reclaim(ctx, "a", id) }},
		{"release shared", func() error { return bare.ReleaseShared(ctx, "a") }},
		{"delete", func() error { return bare.Delete(ctx, "a", listed) }},
		{"open events channel", func() error {
			_, err := bare.OpenEventsChannel(channel.NewHub(nil), "a", id, discardEvents{})
			return err
		}},
	} {
		s.Run(tc.name, func() {
			s.Require().ErrorIs(tc.call(), session.ErrPoolLocked)
		})
	}
	s.Empty(s.d.commands(), "a provider without the lock must not reach the daemon")
	s.True(s.d.has(ws), "the live session's container survives")
}

func (s *ProviderSuite) TestListNeedsNoPoolLock() {
	s.spawnLike("a", s.sessionID("a"))
	got, err := New(s.d).List(s.T().Context(), "a")
	s.Require().NoError(err)
	s.Len(got, 2)
}

func (s *ProviderSuite) otherRootProvider() *Provider {
	s.T().Helper()
	set := newPoolLockSet(s.T().TempDir())
	s.T().Cleanup(set.release)
	p := fast(s.d)
	p.lockSource = set.source
	return p
}

func (s *ProviderSuite) TestRootIDDiffersPerDirectoryAndKeepsPathOutOfTheLabel() {
	base := s.T().TempDir()
	one, two := filepath.Join(base, "pools-one"), filepath.Join(base, "pools-two")
	s.Require().NoError(os.Mkdir(one, 0o700))
	s.Require().NoError(os.Mkdir(two, 0o700))
	a, b := s.rootOf(one), s.rootOf(two)
	s.NotEqual(a, b)
	s.Len(a, 2*rootIDBytes)
	s.NotContains(a, "pools")
}

func (s *ProviderSuite) TestRootIDFailsForAMissingDirectoryInsteadOfHashingItsName() {
	_, err := rootID(filepath.Join(s.T().TempDir(), "gone"))
	s.Require().Error(err)
}

func (s *ProviderSuite) rootOf(dir string) string {
	s.T().Helper()
	id, err := rootID(dir)
	s.Require().NoError(err)
	return id
}

func (s *ProviderSuite) TestRootMismatchNeverPrintsAForeignLabelVerbatim() {
	err := rootMismatch("a", testRoot, "evil\nINJECTED")
	s.NotContains(err.Error(), "INJECTED")
	s.ErrorContains(err, "root invalid")
	s.ErrorContains(rootMismatch("a", testRoot, "00112233445566ff"), "root 00112233445566ff")
}

// foreignSession adds a live session of pool "a" that belongs to another
// pool directory and returns its id and objects.
func (s *ProviderSuite) foreignSession() (id, container, network string) {
	s.T().Helper()
	root, err := s.otherRootProvider().poolRoot("a")
	s.Require().NoError(err)
	id = s.sessionID("a")
	labels := labelsFor("a", id)
	labels[provider.LabelRoot] = root
	container = s.d.add(kindWorkspace, "foreign-ws-"+id, labels)
	network = s.d.add(kindNetwork, "foreign-net-"+id, labels)
	return id, container, network
}

func (s *ProviderSuite) TestAProviderNeverReclaimsStartsOrDeletesAnotherRootsSession() {
	ctx := s.T().Context()
	id, ws, net := s.foreignSession()
	obj, ok := s.d.named(kindWorkspace, "foreign-ws-"+id)
	s.Require().True(ok)
	listed := provider.Resource{Kind: kindWorkspace, UID: ws, Labels: obj.labels}
	s.Require().ErrorIs(s.p.Reclaim(ctx, "a", id), provider.ErrPoolRoot)
	s.Require().ErrorIs(s.p.Start(ctx, "a", id, testStartOptions), provider.ErrPoolRoot)
	s.Require().ErrorIs(s.p.Delete(ctx, "a", listed), provider.ErrPoolRoot)
	s.True(s.d.has(ws))
	s.True(s.d.has(net))
}

func (s *ProviderSuite) TestListLeavesOutAnotherRootsObjectsAndKeepsUnlabelledOnes() {
	id := s.sessionID("a")
	own, _ := s.spawnLike("a", id)
	_, foreignWS, foreignNet := s.foreignSession()
	old := s.d.add(kindWorkspace, "older-build", map[string]string{
		provider.LabelPool: "a", provider.LabelSession: s.sessionID("a"),
	})
	got := s.list()
	var uids []string
	for _, r := range got {
		uids = append(uids, r.UID)
	}
	s.Contains(uids, own)
	s.Contains(uids, old)
	s.NotContains(uids, foreignWS)
	s.NotContains(uids, foreignNet)
}

func (s *ProviderSuite) TestReclaimOfASessionLeavesAnotherRootsSession() {
	ctx := s.T().Context()
	id, ws, net := s.foreignSession()
	own := s.sessionID("a")
	ownWS, ownNet := s.spawnLike("a", own)
	s.Require().NoError(s.p.Reclaim(ctx, "a", own))
	s.False(s.d.has(ownWS))
	s.False(s.d.has(ownNet))
	s.True(s.d.has(ws), "session %s of another root survives", id)
	s.True(s.d.has(net))
}

func (s *ProviderSuite) TestReleaseSharedRemovesAnIdleLegacyBridgeButReuseStaysStrict() {
	ctx := s.T().Context()
	d := &daemon{}
	d.add(kindNetwork, bridgeName("a"), map[string]string{provider.LabelShared: "a"})
	d.objs[0].icc = iccDisabled
	p := fast(d)
	_, err := p.ensureBridge(ctx, "a")
	s.Require().ErrorIs(err, provider.ErrPoolRoot)
	s.Require().NoError(p.ReleaseShared(ctx, "a"))
	s.Zero(d.count(), "the idle legacy bridge is cleared")
	_, err = p.ensureBridge(ctx, "a")
	s.Require().NoError(err)
	bridge, ok := d.named(kindNetwork, bridgeName("a"))
	s.Require().True(ok)
	s.Equal(testRootFor("a"), bridge.labels[provider.LabelRoot])
}

func (s *ProviderSuite) TestARefusedEnforcedSpawnKeepsTheIdleBridge() {
	ctx := s.T().Context()
	spec := s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	_, err := s.p.ensureBridge(ctx, spec.Pool)
	s.Require().NoError(err)
	n, err := s.p.findBridge(ctx, spec.Pool)
	s.Require().NoError(err)
	bridge := n.ID
	root, err := s.otherRootProvider().poolRoot(spec.Pool)
	s.Require().NoError(err)
	labels := labelsFor(spec.Pool, s.sessionID(spec.Pool))
	labels[provider.LabelRoot] = root
	net := s.d.add(kindNetwork, "foreign-net", labels)
	before := s.d.inventory()
	err = s.p.Spawn(ctx, spec)
	s.Require().ErrorIs(err, provider.ErrPoolRoot)
	s.True(s.d.has(bridge), "a refusal before any creation removes nothing")
	s.True(s.d.has(net))
	s.ElementsMatch(before, s.d.inventory())
}

func (s *ProviderSuite) TestReclaimOfAnUnlabelledOlderSessionStillWorks() {
	id := s.sessionID("a")
	old := s.d.add(kindWorkspace, "older-build", map[string]string{
		provider.LabelPool: "a", provider.LabelSession: id,
	})
	s.Require().NoError(s.p.Reclaim(s.T().Context(), "a", id))
	s.False(s.d.has(old))
}

func (s *ProviderSuite) TestEnsureBridgeStampsTheRootAndReusesItForTheSameRoot() {
	ctx := s.T().Context()
	s.spawnLike("a", s.sessionID("a"))
	first, err := s.p.ensureBridge(ctx, "a")
	s.Require().NoError(err)
	again, err := s.p.ensureBridge(ctx, "a")
	s.Require().NoError(err)
	s.Equal(first, again)
	bridge, ok := s.d.named(kindNetwork, bridgeName("a"))
	s.Require().True(ok)
	s.Equal(map[string]string{
		provider.LabelShared: "a",
		provider.LabelRoot:   testRootFor("a"),
	}, bridge.labels)
}

func (s *ProviderSuite) TestEnsureBridgeRefusesAPoolOfAnotherRootAndChangesNothing() {
	ctx := s.T().Context()
	s.spawnLike("a", s.sessionID("a"))
	_, err := s.p.ensureBridge(ctx, "a")
	s.Require().NoError(err)
	before := s.d.inventory()
	calls := len(s.d.commands())

	_, err = s.otherRootProvider().ensureBridge(ctx, "a")
	s.Require().ErrorIs(err, provider.ErrPoolRoot)
	s.ElementsMatch(before, s.d.inventory())
	for _, c := range s.d.commands()[calls:] {
		s.False(slices.Contains([]string{verbCreate, "rm", verbConnect}, c[1]), "%v", c)
	}
}

func (s *ProviderSuite) TestEnsureBridgeRefusesAnUnlabelledObjectOfTheSamePool() {
	ctx := s.T().Context()
	id := s.sessionID("a")
	s.d.add(kindWorkspace, "older-build", map[string]string{
		provider.LabelPool: "a", provider.LabelSession: id,
	})
	_, err := s.p.ensureBridge(ctx, "a")
	s.Require().ErrorIs(err, provider.ErrPoolRoot)
	s.ErrorContains(err, "root none")
	_, created := s.d.named(kindNetwork, bridgeName("a"))
	s.False(created, "a refused pool gets no bridge")
	s.Equal(1, s.d.count())
}

func (s *ProviderSuite) TestEnsureBridgeRefusesABridgeWithoutTheRootLabel() {
	d := &daemon{}
	d.add(kindNetwork, bridgeName("a"), map[string]string{provider.LabelShared: "a"})
	d.objs[0].icc = iccDisabled
	_, err := fast(d).ensureBridge(s.T().Context(), "a")
	s.Require().ErrorIs(err, provider.ErrPoolRoot)
	s.Equal(1, d.count())
}

func (s *ProviderSuite) TestReleaseSharedKeepsABridgeOfAnotherRoot() {
	ctx := s.T().Context()
	bridge := s.createTestBridge()
	err := s.otherRootProvider().ReleaseShared(ctx, "a")
	s.Require().ErrorIs(err, provider.ErrPoolRoot)
	s.True(s.d.has(bridge))
}
