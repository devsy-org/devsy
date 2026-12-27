//go:build !windows

package session

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const reservedID = "p-pool-aaaaaaaaaa"

func (s *StoreSuite) TestAdmitReplacesDeletedKeyAtRetentionBoundary() {
	first := s.admit(canaryKey)
	s.clock = s.clock.Add(2 * KeyRetention)
	s.Equal(first.Session, s.admit(canaryKey).Session, "live keys do not expire")
	deleted := s.move(first.Session.ID, StateQueued, StateReclaiming, StateDeleted)
	s.clock = deleted.Updated.Add(KeyRetention - time.Nanosecond)
	before := s.poolSnapshot()
	s.Equal(Admission{Session: deleted, Existing: true}, s.admit(canaryKey))
	s.Equal(before, s.poolSnapshot())

	s.clock = s.clock.Add(time.Nanosecond)
	next := s.admit(canaryKey)
	s.False(next.Existing)
	s.NotEqual(deleted.ID, next.Session.ID)
	record, err := s.store.loadKey(s.keyDigest(canaryKey))
	s.Require().NoError(err)
	s.Equal(next.Session.ID, record.Session)
	s.Equal(s.clock, record.Created)
	s.Equal(Admission{Session: next.Session, Existing: true}, s.admit(canaryKey))
	old, err := s.store.Load(deleted.ID)
	s.Require().NoError(err)
	s.Equal(deleted, old)
}

func (s *StoreSuite) TestAdmitDoesNotPublishSessionBeforeKey() {
	s.writeReservation(canaryKey, s.clock.Add(-KeyRetention))
	before := s.poolSnapshot()
	s.stubRename(func(*os.Root, string, string) error { return errors.New("disk full") })
	got, err := s.store.Admit(canaryKey)
	s.Require().ErrorContains(err, "disk full")
	s.Zero(got)
	s.NotContains(err.Error(), canaryKey)
	s.Equal(before, s.poolSnapshot())
}

func (s *StoreSuite) TestAdmitRepairsIncompleteReservationOnlyWhenCapacityAllows() {
	useSource(s.T(), fixedReader{0xff})
	blocker := s.create()
	s.writeReservation(canaryKey, s.clock)
	s.clock = s.clock.Add(KeyRetention - time.Nanosecond)
	before := s.poolSnapshot()
	got, err := s.store.Admit(canaryKey)
	s.Require().ErrorIs(err, ErrPoolFull)
	s.Zero(got)
	s.NotContains(err.Error(), canaryKey)
	s.Equal(before, s.poolSnapshot())
	s.move(blocker.ID, StateQueued, StateReclaiming, StateDeleted)

	repaired := s.admit(canaryKey)
	s.True(repaired.Existing)
	s.Equal(reservedID, repaired.Session.ID)
	s.Equal(StateQueued, repaired.Session.State)
	s.Equal(s.clock, repaired.Session.Created)
	s.Equal(blocker.Seq+1, repaired.Session.Seq)
	s.Equal(repaired, s.admit(canaryKey))
	after := s.poolSnapshot()
	name := keysName + "/" + s.keyFile(canaryKey)
	s.Equal(before[name], after[name])
}

func (s *StoreSuite) TestAdmitReplacesExpiredIncompleteReservation() {
	s.writeReservation(canaryKey, s.clock)
	s.clock = s.clock.Add(KeyRetention)
	s.useReservedIDFirst()
	got := s.admit(canaryKey)
	s.False(got.Existing)
	s.NotEqual(reservedID, got.Session.ID)
}

func (s *StoreSuite) TestAdmitChecksIDCollisionsBeforeReservingKey() {
	s.store = s.openWith(Limits{MaxConcurrent: 2})
	useSource(s.T(), fixedReader{0x00})
	s.create()
	before := s.poolSnapshot()
	got, err := s.store.Admit(canaryKey)
	s.Require().ErrorIs(err, ErrExists)
	s.Zero(got)
	s.Equal(before, s.poolSnapshot())
}

func (s *StoreSuite) TestAdmitSkipsIDReservedByAnotherKey() {
	s.writeReservation("alpha", s.clock)
	s.useReservedIDFirst()
	s.store = s.openWith(Limits{MaxConcurrent: 2})
	beta := s.admit("beta")
	s.NotEqual(reservedID, beta.Session.ID)
	alpha := s.admit("alpha")
	s.True(alpha.Existing)
	s.Equal(reservedID, alpha.Session.ID)
	s.Equal(Admission{Session: beta.Session, Existing: true}, s.admit("beta"))
	s.Len(s.names(), 2)
}

func (s *StoreSuite) TestCreateSkipsIDReservedByKey() {
	s.store = s.openWith(Limits{MaxConcurrent: 2})
	s.writeReservation("alpha", s.clock)
	s.useReservedIDFirst()
	created := s.create()
	s.NotEqual(reservedID, created.ID)
	alpha := s.admit("alpha")
	s.True(alpha.Existing)
	s.Equal(reservedID, alpha.Session.ID)
	s.Len(s.names(), 2)
}

func (s *StoreSuite) TestNewIDsFailClosedWhenUnrelatedKeyIsInvalid() {
	s.store = s.openWith(Limits{MaxConcurrent: 2})
	name := s.keyFile("alpha")
	s.Require().NoError(s.store.keys.WriteFile(name, []byte(`{"v":2}`), fileMode))
	before := s.poolSnapshot()
	created, err := s.store.create()
	s.Require().ErrorIs(err, errInvalidKeyRecord)
	s.Zero(created)
	got, err := s.store.Admit("beta")
	s.Require().ErrorIs(err, errInvalidKeyRecord)
	s.Zero(got)
	s.Equal(before, s.poolSnapshot())
}

func (s *StoreSuite) useReservedIDFirst() {
	useSource(s.T(), bytes.NewReader(append(make([]byte, 7), bytes.Repeat([]byte{0xff}, 7)...)))
}

func (s *StoreSuite) TestPruneKeysRemovesOnlyExpiredRecords() {
	s.store = s.openWith(Limits{MaxConcurrent: 3})
	deleted := s.admit("deleted").Session
	s.move(deleted.ID, StateQueued, StateReclaiming, StateDeleted)
	s.admit("live")
	s.writeReservation("old missing", s.clock)
	s.clock = s.clock.Add(time.Minute)
	s.writeReservation("recent missing", s.clock)
	recent := s.admit("recently deleted").Session
	s.move(recent.ID, StateQueued, StateReclaiming, StateDeleted)
	s.clock = s.clock.Add(KeyRetention - time.Minute)

	removed, err := s.store.PruneKeys()
	s.Require().NoError(err)
	s.Equal(2, removed)
	_, err = s.store.Load(deleted.ID)
	s.Require().ErrorIs(err, ErrNotFound)
	s.FileExists(filepath.Join(s.dir, fileName(recent.ID)))
	s.ElementsMatch(
		[]string{s.keyFile("live"), s.keyFile("recent missing"), s.keyFile("recently deleted")},
		dirNames(s, s.layout.KeysDir()),
	)
	removed, err = s.store.PruneKeys()
	s.Require().NoError(err)
	s.Zero(removed)
}

func (s *StoreSuite) TestAdmitRefusesNoncanonicalKeyRecords() {
	hash := s.keyDigest(canaryKey)
	other := strings.Repeat("0", 64)
	canonical := s.keyJSON(hash, reservedID, s.clock)
	for label, data := range map[string]string{
		"duplicate":  strings.Replace(canonical, `"v":2`, `"v":2,"v":2`, 1),
		"case":       strings.Replace(canonical, `"hash"`, `"Hash"`, 1),
		"wrong hash": s.keyJSON(other, reservedID, s.clock),
		"foreign ID": s.keyJSON(hash, "p-pool-other-aaaaaaaaaa", s.clock),
		"bad ID":     s.keyJSON(hash, "not-an-id", s.clock),
		"zero time":  s.keyJSON(hash, reservedID, time.Time{}),
		"trailing":   canonical + " ",
		"unknown":    strings.TrimSuffix(canonical, "}") + `,"note":"` + canaryKey + `"}`,
	} {
		s.Require().NoError(s.store.keys.WriteFile(s.keyFile(canaryKey), []byte(data), fileMode))
		got, err := s.store.Admit(canaryKey)
		s.Require().ErrorIs(err, errInvalidKeyRecord, label)
		s.Zero(got)
		s.NotContains(err.Error(), canaryKey)
		removed, err := s.store.PruneKeys()
		s.Require().ErrorIs(err, errInvalidKeyRecord, label)
		s.Zero(removed)
	}
}

func (s *StoreSuite) TestAdmitRefusesUnsafeKeyFiles() {
	name := s.keyFile(canaryKey)
	s.Require().
		NoError(s.store.keys.WriteFile(name, []byte(strings.Repeat(" ", maxFileBytes+1)), fileMode))
	_, err := s.store.Admit(canaryKey)
	s.Require().ErrorIs(err, errTooLarge)
	s.Require().NoError(s.store.keys.Remove(name))

	s.writeReservation("target", s.clock)
	for _, target := range []string{s.keyFile("target"), "missing-target"} {
		s.Require().NoError(s.store.keys.Symlink(target, name))
		_, err = s.store.Admit(canaryKey)
		s.Require().ErrorIs(err, errUnexpectedEntry)
		_, err = s.store.PruneKeys()
		s.Require().ErrorIs(err, errUnexpectedEntry)
		s.Require().NoError(s.store.keys.Remove(name))
	}
	s.Require().NoError(syscall.Mkfifo(filepath.Join(s.layout.KeysDir(), name), fileMode))
	_, err = s.store.Admit(canaryKey)
	s.Require().ErrorIs(err, errUnexpectedEntry)
	_, err = s.store.PruneKeys()
	s.Require().ErrorIs(err, errUnexpectedEntry)
}

func (s *StoreSuite) TestMovedKeysDirectoryRefusesOperationsAndOpenRefusesSymlink() {
	other := s.newLayout(storePool)
	s.Require().NoError(os.MkdirAll(other.Dir(), dirMode))
	s.Require().NoError(os.Rename(s.layout.KeysDir(), other.KeysDir()))
	kept := filepath.Join(other.KeysDir(), ".tmp-1")
	s.Require().NoError(os.WriteFile(kept, nil, fileMode))
	_, err := s.store.List()
	s.Require().ErrorIs(err, errStoreMoved)
	_, err = s.store.Admit(canaryKey)
	s.Require().ErrorIs(err, errStoreMoved)
	_, _, err = s.store.Promote()
	s.Require().ErrorIs(err, errStoreMoved)
	_, err = s.store.PruneKeys()
	s.Require().ErrorIs(err, errStoreMoved)

	s.Require().NoError(os.Symlink(other.KeysDir(), s.layout.KeysDir()))
	_, err = OpenStore(s.dir, storePool, s.lock, Limits{MaxConcurrent: 1})
	s.Require().ErrorIs(err, errNotDirectory)
	s.Equal([]string{".tmp-1"}, dirNames(s, other.KeysDir()))
}

func (s *StoreSuite) TestOpenStoreRemovesOnlyRegularNumberedTempsFromKeys() {
	const foreign = ".tmp-abc"
	root := s.store.keys
	s.Require().NoError(root.WriteFile(".tmp-1", nil, fileMode))
	s.Require().NoError(root.WriteFile(foreign, nil, fileMode))
	s.Require().NoError(root.Symlink(foreign, ".tmp-2"))
	s.Require().NoError(root.Mkdir(".tmp-3", dirMode))
	_, err := OpenStore(s.dir, storePool, s.lock, Limits{MaxConcurrent: 1})
	s.Require().ErrorIs(err, errUnexpectedEntry)
	s.Equal([]string{".tmp-1", ".tmp-2", ".tmp-3", foreign}, dirNames(s, s.layout.KeysDir()))
	for _, name := range []string{".tmp-2", ".tmp-3", foreign} {
		s.Require().NoError(root.Remove(name))
	}
	s.open()
	s.Empty(dirNames(s, s.layout.KeysDir()))
}

func (s *StoreSuite) keyDigest(key string) string {
	hash, err := s.store.hashKey(key)
	s.Require().NoError(err)
	return hash
}

func (s *StoreSuite) keyFile(key string) string { return s.keyDigest(key) + fileExt }

func (s *StoreSuite) writeReservation(key string, created time.Time) {
	data := s.keyJSON(s.keyDigest(key), reservedID, created)
	s.Require().NoError(s.store.keys.WriteFile(s.keyFile(key), []byte(data), fileMode))
}

func (s *StoreSuite) keyJSON(hash, id string, created time.Time) string {
	stamp, err := created.MarshalJSON()
	s.Require().NoError(err)
	return fmt.Sprintf(`{"v":2,"hash":%q,"session":%q,"created":%s}`, hash, id, stamp)
}

func (s *StoreSuite) TestLookupKeyReportsOnlyLiveKeysAndNeverAdmits() {
	_, err := s.store.LookupKey(canaryKey)
	s.Require().ErrorIs(err, ErrNotFound, "unknown key")

	s.writeReservation("incomplete", s.clock)
	_, err = s.store.LookupKey("incomplete")
	s.Require().ErrorIs(err, ErrNotFound, "key without a session")

	live := s.admit(canaryKey)
	got, err := s.store.LookupKey(canaryKey)
	s.Require().NoError(err)
	s.Equal(live.Session, got)

	deleted := s.move(live.Session.ID, StateQueued, StateReclaiming, StateDeleted)
	s.clock = deleted.Updated.Add(KeyRetention - time.Nanosecond)
	got, err = s.store.LookupKey(canaryKey)
	s.Require().NoError(err)
	s.Equal(deleted, got)
	before := s.poolSnapshot()
	s.clock = s.clock.Add(time.Nanosecond)
	_, err = s.store.LookupKey(canaryKey)
	s.Require().ErrorIs(err, ErrNotFound, "deleted past retention")
	s.Equal(before, s.poolSnapshot(), "lookup is read-only")
}
