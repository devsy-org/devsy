package docker

import (
	"slices"

	"github.com/devsy-org/devsy/pkg/pool/egress/channel"
	"github.com/devsy-org/devsy/pkg/pool/provider"
	"github.com/devsy-org/devsy/pkg/pool/session"
)

func (s *ProviderSuite) TestProviderWithoutThePoolLockRefusesBeforeAnyDockerCall() {
	ctx := s.T().Context()
	bare := New(s.d)
	id := s.sessionID("a")
	ws, _ := s.spawnLike("a", id)
	listed := provider.Resource{Kind: kindWorkspace, UID: ws, Labels: labelsFor("a", id)}
	spec := s.spec()
	for _, tc := range []struct {
		name string
		call func() error
	}{
		{"spawn", func() error { return bare.Spawn(ctx, spec) }},
		{"start", func() error { return bare.Start(ctx, "a", id) }},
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
	a, b := rootID("/pools/one/a"), rootID("/pools/two/a")
	s.NotEqual(a, b)
	s.Len(a, 2*rootIDBytes)
	s.NotContains(a, "pools")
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

func (s *ProviderSuite) TestReclaimOfASessionLeavesAnotherRootsBridge() {
	ctx := s.T().Context()
	bridge := s.createTestBridge()
	other := s.otherRootProvider()
	id := s.sessionID("a")
	ws, _ := s.spawnLike("a", id)
	s.Require().NoError(other.Reclaim(ctx, "a", id))
	s.False(s.d.has(ws))
	s.True(s.d.has(bridge), "a bridge of another root is never removed")
}
