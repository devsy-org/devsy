//go:build !windows

package docker

import (
	"os"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *ProviderSuite) heldLock(pool string) (*session.Lock, session.Layout) {
	s.T().Helper()
	layout, err := session.NewLayout(s.T().TempDir(), pool)
	s.Require().NoError(err)
	lock, err := layout.Lock()
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = lock.Release() })
	return lock, layout
}

func (s *ProviderSuite) TestProviderActsOnAPoolThroughTheHeldSessionLock() {
	ctx := s.T().Context()
	lock, layout := s.heldLock("a")
	p := New(s.d, WithPoolLock(lock))
	spec := s.spec()
	s.Require().NoError(p.Spawn(ctx, spec))
	for _, r := range s.d.inventory() {
		s.Equal(s.rootOf(layout.Dir()), r.Labels[provider.LabelRoot], r.Name)
	}
	s.Require().NoError(p.Reclaim(ctx, "a", spec.Session))
	s.Zero(s.d.count())
}

func (s *ProviderSuite) TestSecondProviderWithoutTheLockCannotReclaimALiveSession() {
	ctx := s.T().Context()
	lock, _ := s.heldLock("a")
	owner := New(s.d, WithPoolLock(lock))
	spec := s.spec()
	s.Require().NoError(owner.Spawn(ctx, spec))
	live := s.d.inventory()
	calls := len(s.d.commands())

	other, _ := s.heldLock("b")
	for name, second := range map[string]*Provider{
		"no lock":        New(s.d),
		"nil lock":       New(s.d, WithPoolLock((*session.Lock)(nil))),
		"another pool's": New(s.d, WithPoolLock(other)),
	} {
		s.Run(name, func() {
			s.Require().ErrorIs(second.Reclaim(ctx, "a", spec.Session), session.ErrPoolLocked)
			s.Require().
				ErrorIs(second.Start(ctx, "a", spec.Session, testStartOptions), session.ErrPoolLocked)
		})
	}
	s.Len(s.d.commands(), calls, "the refused providers made no docker call")
	s.ElementsMatch(live, s.d.inventory(), "the live session's containers survive")
}

func (s *ProviderSuite) TestProviderRefusesOnceItsLockIsReleased() {
	ctx := s.T().Context()
	lock, _ := s.heldLock("a")
	p := New(s.d, WithPoolLock(lock))
	spec := s.spec()
	s.Require().NoError(p.Spawn(ctx, spec))
	live := s.d.inventory()
	s.Require().NoError(lock.Release())
	s.Require().ErrorIs(p.Reclaim(ctx, "a", spec.Session), session.ErrPoolLocked)
	s.ElementsMatch(live, s.d.inventory())
}

func (s *ProviderSuite) TestTheSameDirectoryHasOneRootEvenThroughASymlink() {
	_, layout := s.heldLock("a")
	link := s.T().TempDir() + "/link"
	s.Require().NoError(os.Symlink(layout.Dir(), link))
	s.Equal(s.rootOf(layout.Dir()), s.rootOf(link))
}
