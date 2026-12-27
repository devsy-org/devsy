//go:build !windows

package docker

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/devsy-org/devsy/internal/pool/session"
)

func (s *ProviderSuite) TestReclaimThatCannotCheckOwnershipSaysSoAndRemovesNothing() {
	id := s.sessionID("a")
	ws, net := s.spawnLike("a", id)
	_, foreignWS, _ := s.foreignSession()
	before := s.d.inventory()
	s.d.failAt = len(s.d.commands()) + 1
	err := s.p.Reclaim(s.T().Context(), "a", id)
	s.Require().ErrorIs(err, provider.ErrOwnershipUnverified)
	s.ErrorIs(err, errInjected)
	s.ElementsMatch(before, s.d.inventory())
	s.True(s.d.has(ws))
	s.True(s.d.has(net))
	s.True(s.d.has(foreignWS))
}

func (s *ProviderSuite) TestReclaimThatCannotTakeTheSessionLockSaysSoAndRemovesNothing() {
	ctx := s.T().Context()
	id := s.sessionID("a")
	s.spawnLike("a", id)
	before := s.d.inventory()
	unlock, err := s.p.locks.lock(ctx, id)
	s.Require().NoError(err)
	defer unlock()
	wait, cancel := context.WithTimeout(ctx, 50*time.Millisecond)
	defer cancel()
	err = s.p.Reclaim(wait, "a", id)
	s.Require().ErrorIs(err, provider.ErrOwnershipUnverified)
	s.ErrorIs(err, context.DeadlineExceeded)
	s.ElementsMatch(before, s.d.inventory())
}

func (s *ProviderSuite) TestStartKeepsTheSessionWhenTheBridgePreflightRefuses() {
	ctx := s.T().Context()
	spec := s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	s.Require().NoError(s.p.Spawn(ctx, spec))
	root, err := s.otherRootProvider().poolRoot(spec.Pool)
	s.Require().NoError(err)
	labels := labelsFor(spec.Pool, s.sessionID(spec.Pool))
	labels[provider.LabelRoot] = root
	s.d.add(kindNetwork, "foreign-net", labels)
	before := s.d.inventory()
	err = s.p.Start(ctx, spec.Pool, spec.Session, testStartOptions)
	s.Require().ErrorIs(err, provider.ErrPoolRoot)
	s.NotErrorIs(err, ErrReclaimIncomplete)
	s.ElementsMatch(before, s.d.inventory(), "a refusal before any change sweeps nothing")
}

func (s *ProviderSuite) TestStartThatCannotTakeTheBridgeLockSweepsNothing() {
	ctx := s.T().Context()
	spec := s.readyEgressSpec()
	s.p.waitReady = readyImmediately
	s.Require().NoError(s.p.Spawn(ctx, spec))
	before := s.d.inventory()
	unlock, err := s.p.lockBridge(ctx, spec.Pool)
	s.Require().NoError(err)
	defer unlock()
	wait, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	defer cancel()
	err = s.p.Start(wait, spec.Pool, spec.Session, testStartOptions)
	s.Require().ErrorIs(err, context.DeadlineExceeded)
	s.NotErrorIs(err, ErrReclaimIncomplete)
	s.ElementsMatch(before, s.d.inventory(), "a lock timeout changes nothing")
}

// flakyLock passes Verify until fail is set, as a lock lost mid-operation.
type flakyLock struct {
	PoolLock
	fail *bool
}

func (l flakyLock) Verify() error {
	if *l.fail {
		return errors.New("lock lost")
	}
	return l.PoolLock.Verify()
}

func (s *ProviderSuite) flakyProvider() (*Provider, *bool) {
	s.T().Helper()
	fail := false
	p := fast(s.d)
	p.lockSource = func(pool string) (PoolLock, error) {
		l, err := sharedLocks.source(pool)
		return flakyLock{PoolLock: l, fail: &fail}, err
	}
	return p, &fail
}

func (s *ProviderSuite) TestALockLostBeforeTheBridgeIsUsedRefusesWithoutRollback() {
	p, fail := s.flakyProvider()
	*fail = true
	used, rolledBack := false, false
	err := p.withBridge(s.T().Context(), "a", func(netInfo) error {
		used = true
		return nil
	}, func(err error) error {
		rolledBack = true
		return err
	})
	s.Require().ErrorIs(err, session.ErrPoolLocked)
	s.False(used)
	s.False(rolledBack)
}

func (s *ProviderSuite) TestALockLostOnTheRetryRunsTheRollbackForWhatTheFirstTryMade() {
	p, fail := s.flakyProvider()
	missing := &CommandError{Err: errInjected, Stderr: "network was not found"}
	rolledBack := 0
	err := p.withBridge(s.T().Context(), "a", func(netInfo) error {
		*fail = true
		return missing
	}, func(err error) error {
		rolledBack++
		return err
	})
	s.Require().ErrorIs(err, session.ErrPoolLocked)
	s.Equal(1, rolledBack, "use ran and created things, so the caller must roll them back")
}

func (s *ProviderSuite) TestAKeptLegacyBridgeStaysAfterReleaseAndReclaim() {
	ctx := s.T().Context()
	bridge := s.d.add(kindNetwork, bridgeName("a"), map[string]string{provider.LabelShared: "a"})
	s.d.objs[len(s.d.objs)-1].icc = iccDisabled
	s.startUnlabelledEndpoint(bridge)
	s.Require().NoError(s.p.ReleaseShared(ctx, "a"))
	s.True(s.d.has(bridge), "a legacy bridge with endpoints is kept, not reported")
	id := s.sessionID("a")
	s.spawnLike("a", id)
	s.Require().NoError(s.p.Reclaim(ctx, "a", id))
	s.True(s.d.has(bridge))
}

func (s *ProviderSuite) TestAnotherRootsEgressFilesSurviveARefusedReclaimAndStart() {
	ctx := s.T().Context()
	s.p.stateDir = filepath.Join(shortEgressDir(s.T()), "s")
	id, ws, _ := s.foreignSession()
	sc := scope{pool: "a", session: id}
	config := s.p.configPath(sc)
	socket, err := s.p.EventsSocketPath("a", id)
	s.Require().NoError(err)
	for _, path := range []string{config, socket} {
		s.Require().NoError(os.MkdirAll(filepath.Dir(path), 0o700))
		s.Require().NoError(os.WriteFile(path, []byte("foreign"), 0o600))
	}
	s.Require().ErrorIs(s.p.Reclaim(ctx, "a", id), provider.ErrPoolRoot)
	s.Require().ErrorIs(s.p.Start(ctx, "a", id, testStartOptions), provider.ErrPoolRoot)
	for _, path := range []string{config, socket} {
		s.FileExists(path)
	}
	s.True(s.d.has(ws))
}
