//go:build !windows

package session

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (s *StoreSuite) TestAdmitAndPromoteOnlyReadTargetSessions() {
	const retained = 500
	const alphabet = "abcdefghijklmnopqrstuvwxyz"
	for i := range retained {
		sess := validSession()
		sess.ID = fmt.Sprintf("p-pool-aaaaaaaa%c%c", alphabet[i/26], alphabet[i%26])
		sess.State, sess.Started, sess.Seq = StateDeleted, true, uint64(i+1)
		s.writeSession(sess)
	}
	lim := Limits{MaxConcurrent: 2, MaxQueued: 2}
	s.store = s.openWith(lim)
	first := s.admit("first").Session
	s.promote()
	waiting := s.admit("waiting").Session
	s.store = s.openWith(lim)

	var reads []string
	s.store.onRead = func(id string) { reads = append(reads, id) }
	fresh := s.admit("new").Session
	s.Equal(uint64(retained+3), fresh.Seq)
	s.Empty(reads)
	s.Equal(first.ID, s.admit("first").Session.ID)
	s.Equal([]string{first.ID}, reads)
	reads = nil
	s.Equal(waiting.ID, s.promote().ID)
	s.Equal([]string{waiting.ID}, reads)
	reads = nil
	s.False(s.admit("last available slot").Existing)
	s.Empty(reads)
}

func (s *StoreSuite) TestAdmitRejectsExternallyAddedCorruptSession() {
	s.writeFile(fileName(reservedID), "corrupt session")
	before := s.poolSnapshot()
	_, err := s.store.Admit(canaryKey)
	s.Require().ErrorIs(err, errInvalidSession)
	s.Equal(before, s.poolSnapshot())
}

func (s *StoreSuite) TestAdmitCountsExternallyAddedQueuedSession() {
	s.writeSession(validSession())
	s.assertPoolFull()
}

func (s *StoreSuite) TestAdmitNoticesExternallyRemovedSession() {
	queued := s.admit("initial").Session
	s.Require().NoError(os.Remove(filepath.Join(s.dir, fileName(queued.ID))))
	s.False(s.admit(canaryKey).Existing)
}

func (s *StoreSuite) TestAdmitNoticesInPlaceSessionChange() {
	queued := s.admit("initial").Session
	path := filepath.Join(s.dir, fileName(queued.ID))
	info, err := os.Stat(path)
	s.Require().NoError(err)
	s.writeFile(fileName(queued.ID), strings.Repeat("x", int(info.Size())))
	changed := info.ModTime().Add(time.Minute)
	s.Require().NoError(os.Chtimes(path, changed, changed))
	_, err = s.store.Admit(canaryKey)
	s.Require().ErrorIs(err, errInvalidSession)
}

func (s *StoreSuite) TestCapacityIndexMatchesScanAcrossSessionStates() {
	cases := []struct {
		state   State
		started bool
		active  int
	}{
		{StateQueued, false, 0},
		{StateSpawning, false, 1},
		{StateReady, true, 1},
		{StateBusy, false, 1},
		{StateIdle, true, 1},
		{StateFailed, false, 1},
		{StateReclaiming, false, 0},
		{StateReclaiming, true, 1},
		{StateOrphaned, false, 0},
		{StateOrphaned, true, 1},
		{StateDeleted, true, 0},
	}
	var active int
	for i, tc := range cases {
		sess := validSession()
		sess.ID = "p-pool-" + strings.Repeat(string(rune('a'+i)), idSuffixLen)
		sess.State, sess.Started = tc.state, tc.started
		s.writeSession(sess)
		active += tc.active
	}
	s.store = s.openWith(Limits{MaxConcurrent: active, MaxQueued: 1})
	s.assertIndexMatchesScan(active, 1)
	s.assertPoolFull()

	s.move(reservedID, StateQueued, StateReclaiming)
	s.assertIndexMatchesScan(active, 0)
	s.admit("replacement")
	s.assertIndexMatchesScan(active, 1)
	s.assertPoolFull()
}

func (s *StoreSuite) assertIndexMatchesScan(active, queued int) {
	list, err := s.store.List()
	s.Require().NoError(err)
	var scan capacity
	for _, sess := range list {
		scan.add(sess)
	}
	index := s.lock.capacity.stats
	s.Equal(scan, index)
	s.Equal(active, index.active)
	s.Equal(queued, index.queued)
}

func (s *StoreSuite) TestAdmitRebuildsCapacityAfterFailedTransitionSync() {
	s.store = s.openWith(Limits{MaxConcurrent: 1, MaxQueued: 1})
	running := s.admit("running").Session
	s.promote()
	waiting := s.admit("waiting").Session
	fail := true
	s.stubSync(func(root *os.Root) error {
		if root == s.store.root && fail {
			return errInjectedIO
		}
		return syncDirectory(root)
	})
	_, err := s.store.Transition(waiting.ID, StateQueued, StateReclaiming, "")
	s.Require().ErrorIs(err, errInjectedIO)
	onDisk, err := s.store.Load(waiting.ID)
	s.Require().NoError(err)
	s.Require().Equal(StateReclaiming, onDisk.State)

	var reads []string
	s.store.onRead = func(id string) { reads = append(reads, id) }
	fail = false
	s.admit("replacement")
	s.ElementsMatch([]string{running.ID, waiting.ID}, reads)
	s.assertPoolFull()
}

func (s *StoreSuite) TestStoresOnSameLockShareCapacity() {
	other := s.open()
	queued := s.admit("first").Session
	next, ok, err := other.Promote()
	s.Require().NoError(err)
	s.True(ok)
	s.Equal(queued.ID, next.ID)
	s.assertPoolFull()
	s.clock = s.clock.Add(time.Minute)
	s.move(queued.ID, StateSpawning, StateReclaiming, StateDeleted)
	replacement, err := other.Admit("replacement")
	s.Require().NoError(err)
	s.Equal(queued.Seq+1, replacement.Session.Seq)
}
