//go:build !windows

package session

import (
	"crypto/hmac"
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func (s *StoreSuite) TestKeyFileNameUsesPersistentPoolSecret() {
	first := s.admit(canaryKey)
	want := s.keyFile(canaryKey)
	s.Equal([]string{want}, dirNames(s, s.layout.KeysDir()))
	s.NotEqual(fmt.Sprintf("%x.json", sha256.Sum256([]byte(canaryKey))), want)
	file, err := s.lock.root.Stat(keySecretName)
	s.Require().NoError(err)
	s.Equal(os.FileMode(fileMode), file.Mode().Perm())
	secret, err := readRegular(s.lock.root, keySecretName)
	s.Require().NoError(err)
	s.Require().Len(secret, keySecretSize)
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write([]byte(canaryKey))
	s.Equal(fmt.Sprintf("%x.json", mac.Sum(nil)), want)

	s.store = s.open()
	s.Equal(want, s.keyFile(canaryKey))
	s.Equal(first.Session, s.admit(canaryKey).Session)
	s.Equal([]string{want}, dirNames(s, s.layout.KeysDir()))

	other := s.newLayout(storePool)
	lock, err := other.Lock()
	s.Require().NoError(err)
	defer func() { _ = lock.Release() }()
	st, err := OpenStore(other.SessionsDir(), storePool, lock, Limits{MaxConcurrent: 1})
	s.Require().NoError(err)
	defer func() { _ = st.Close() }()
	_, err = st.Admit(canaryKey)
	s.Require().NoError(err)
	s.NotContains(dirNames(s, other.KeysDir()), want)
}

func (s *StoreSuite) TestOpenStoreRefusesInvalidKeySecrets() {
	root := s.lock.root
	secret, err := readRegular(root, keySecretName)
	s.Require().NoError(err)
	s.Require().Len(secret, keySecretSize)
	short := secret[:keySecretSize-1]
	s.Require().NoError(root.Rename(keySecretName, "other"))
	for label, install := range map[string]func() error{
		"wrong size": func() error { return root.WriteFile(keySecretName, short, fileMode) },
		"symlink":    func() error { return root.Symlink("other", keySecretName) },
		"directory":  func() error { return root.Mkdir(keySecretName, dirMode) },
		"unreadable": func() error { return root.WriteFile(keySecretName, secret, 0) },
	} {
		s.Run(label, func() {
			if label == "unreadable" && os.Geteuid() == 0 {
				s.T().Skip("root can read files with mode 0000")
			}
			s.Require().NoError(install())
			got, err := OpenStore(s.dir, storePool, s.lock, Limits{MaxConcurrent: 1})
			s.Require().ErrorContains(err, "pool key secret")
			s.Nil(got)
			s.False(strings.Contains(err.Error(), string(short)), "error leaked raw secret bytes")
			s.False(
				strings.Contains(err.Error(), fmt.Sprintf("%x", short)),
				"error leaked hex secret bytes",
			)
			s.False(
				strings.Contains(err.Error(), fmt.Sprintf("%q", short)),
				"error leaked quoted secret bytes",
			)
			s.Require().NoError(root.Remove(keySecretName))
		})
	}
}

func (s *StoreSuite) TestKeyOperationsRefuseMissingOrChangedSecret() {
	s.store = s.openWith(Limits{MaxConcurrent: 3})
	queued := s.admit("initial").Session
	deleted := s.move(queued.ID, StateQueued, StateReclaiming, StateDeleted)
	s.clock = s.clock.Add(KeyRetention)
	root := s.lock.root
	secret := s.store.secret
	other := append([]byte(nil), secret...)
	other[0] ^= 1
	for label, install := range map[string]func() error{
		"missing": func() error { return root.Remove(keySecretName) },
		"changed": func() error { return root.WriteFile(keySecretName, other, fileMode) },
	} {
		s.Run(label, func() {
			s.Require().NoError(install())
			defer func() { s.Require().NoError(root.WriteFile(keySecretName, secret, fileMode)) }()
			before := s.poolSnapshot()
			_, admitErr := s.store.Admit(canaryKey)
			_, createErr := s.store.create()
			_, listErr := s.store.List()
			_, pruneErr := s.store.PruneKeys()
			for _, err := range []error{admitErr, createErr, listErr, pruneErr} {
				s.Require().ErrorIs(err, ErrKeyLayout)
				s.assertNoSecretBytes(err, secret, other)
			}
			s.Equal(before, s.poolSnapshot())
			s.FileExists(filepath.Join(s.dir, fileName(deleted.ID)))
		})
	}
}

func (s *StoreSuite) TestOpenStoreRequires0600SecretMode() {
	for _, mode := range []os.FileMode{0o644, 0o640, 0o400} {
		s.changeKeySecretMode(mode)
		got, err := OpenStore(s.dir, storePool, s.lock, Limits{MaxConcurrent: 1})
		if got != nil {
			s.Require().NoError(got.Close())
		}
		s.Require().ErrorContains(err, "key-secret")
		s.ErrorContains(err, "0600")
		s.assertNoSecretBytes(err, s.store.secret)
	}
	s.changeKeySecretMode(fileMode)
	s.open()
}

func (s *StoreSuite) TestFreshPoolWorksUnderStrictUmask() {
	layout := s.newLayout("strict")
	old := syscall.Umask(0o277)
	s.T().Cleanup(func() { syscall.Umask(old) })
	s.useFreshPool(layout)
	syscall.Umask(old)
	for _, dir := range []string{filepath.Dir(layout.Dir()), layout.Dir(), layout.SessionsDir(), layout.KeysDir()} {
		info, err := os.Stat(dir)
		s.Require().NoError(err)
		s.Equal(os.FileMode(dirMode), info.Mode().Perm(), dir)
	}
	for _, file := range []string{lockName, keySecretName} {
		info, err := os.Stat(filepath.Join(layout.Dir(), file))
		s.Require().NoError(err)
		s.Equal(os.FileMode(fileMode), info.Mode().Perm(), file)
	}
	s.useFreshPool(layout)
}

const writeOnlyDirMode os.FileMode = 0o300

func (s *StoreSuite) TestFreshPoolUnderAWriteOnlyParent() {
	parent := filepath.Join(s.T().TempDir(), "parent")
	s.Require().NoError(os.Mkdir(parent, dirMode))
	s.Require().NoError(os.Chmod(parent, writeOnlyDirMode))
	s.T().Cleanup(func() { _ = os.Chmod(parent, dirMode) })
	layout, err := NewLayout(parent, "p")
	s.Require().NoError(err)
	lock, err := layout.Lock()
	s.Require().NoError(err)
	s.Require().NoError(lock.Release())
	s.Require().NoError(os.Chmod(parent, dirMode))
	info, err := os.Stat(layout.Dir())
	s.Require().NoError(err)
	s.Equal(os.FileMode(dirMode), info.Mode().Perm())
}

func (s *StoreSuite) useFreshPool(layout Layout) {
	lock, err := layout.Lock()
	s.Require().NoError(err)
	defer func() { _ = lock.Release() }()
	st, err := OpenStore(layout.SessionsDir(), "strict", lock, Limits{MaxConcurrent: 1})
	s.Require().NoError(err)
	defer func() { _ = st.Close() }()
	_, err = st.Admit(canaryKey)
	s.Require().NoError(err)
}

func (s *StoreSuite) TestAdmitRefusesModeChangedAfterOpen() {
	s.changeKeySecretMode(0o644)
	before := s.poolSnapshot()
	_, err := s.store.Admit(canaryKey)
	s.Require().ErrorIs(err, ErrKeyLayout)
	s.ErrorContains(err, "0600")
	s.assertNoSecretBytes(err, s.store.secret)
	s.Equal(before, s.poolSnapshot())
}

func (s *StoreSuite) changeKeySecretMode(mode os.FileMode) {
	s.Require().NoError(s.lock.root.Chmod(keySecretName, mode))
}

func (s *StoreSuite) assertNoSecretBytes(err error, secrets ...[]byte) {
	for _, secret := range secrets {
		text := err.Error()
		s.False(strings.Contains(text, string(secret)), "error leaked raw secret bytes")
		s.False(strings.Contains(text, fmt.Sprintf("%x", secret)), "error leaked hex secret bytes")
		s.False(
			strings.Contains(text, fmt.Sprintf("%q", secret)),
			"error leaked quoted secret bytes",
		)
	}
}

func (s *StoreSuite) TestUnexpectedEntriesBlockAdmitListAndPrune() {
	session := s.admit("existing").Session
	s.move(session.ID, StateQueued, StateReclaiming, StateDeleted)
	s.clock = s.clock.Add(KeyRetention)
	const name = ".tmp-foreign\nnotes"
	for dir, path := range map[string]string{
		keysName: s.layout.KeysDir(), sessionsName: s.layout.SessionsDir(),
	} {
		s.Run(dir, func() {
			entry := filepath.Join(path, name)
			s.Require().NoError(os.WriteFile(entry, []byte(canaryKey), fileMode))
			defer func() { s.Require().NoError(os.Remove(entry)) }()
			before := s.poolSnapshot()
			_, admitErr := s.store.Admit("existing")
			_, freshErr := s.store.Admit("fresh")
			_, listErr := s.store.List()
			_, pruneErr := s.store.PruneKeys()
			for _, err := range []error{admitErr, freshErr, listErr, pruneErr} {
				s.Require().ErrorIs(err, errUnexpectedEntry)
				s.Contains(err.Error(), dir+":")
				s.Contains(err.Error(), fmt.Sprintf("%q", name))
				s.NotContains(err.Error(), path)
				s.NotContains(err.Error(), canaryKey)
			}
			s.Equal(before, s.poolSnapshot())
		})
	}
}

func (s *StoreSuite) TestPruneSurvivesInterruptedKeyRemoval() {
	deleted := s.admit("deleted").Session
	s.move(deleted.ID, StateQueued, StateReclaiming, StateDeleted)
	keyless := s.create()
	s.move(keyless.ID, StateQueued, StateReclaiming, StateDeleted)
	s.clock = s.clock.Add(KeyRetention)

	fail := true
	s.stubSync(func(root *os.Root) error {
		if root == s.store.keys && fail {
			return errInjectedIO
		}
		return syncDirectory(root)
	})
	removed, err := s.store.PruneKeys()
	s.Require().ErrorIs(err, errInjectedIO)
	s.Equal(1, removed)
	s.Empty(dirNames(s, s.layout.KeysDir()))
	s.Len(s.names(), 2)

	fail = false
	s.store = s.open()
	removed, err = s.store.PruneKeys()
	s.Require().NoError(err)
	s.Zero(removed)
	s.Empty(s.names())
	s.Equal(uint64(1), s.admit("new").Session.Seq)
}

func (s *StoreSuite) TestOldKeyLayoutRefusedOnOpenAndDuringOperations() {
	s.admit("current")
	name := s.writePlainHashRecord()
	s.Require().NoError(s.store.keys.WriteFile(".tmp-9", nil, fileMode))
	before := s.poolSnapshot()
	s.assertOpenRefusesKeyLayout(name)
	_, retryErr := s.store.Admit("current")
	_, admitErr := s.store.Admit(canaryKey)
	_, listErr := s.store.List()
	_, pruneErr := s.store.PruneKeys()
	for _, err := range []error{retryErr, admitErr, listErr, pruneErr} {
		s.assertKeyLayoutError(err, name)
	}
	s.Equal(before, s.poolSnapshot())
}

func (s *StoreSuite) TestOldKeyLayoutWithoutSecretIsNotModified() {
	name := s.writePlainHashRecord()
	s.Require().NoError(s.store.keys.WriteFile(".tmp-9", nil, fileMode))
	s.Require().NoError(s.lock.root.Remove(keySecretName))
	s.Require().NoError(s.lock.root.Remove(sessionsName))
	before := s.poolSnapshot()
	s.assertOpenRefusesKeyLayout(name)
	s.Equal(before, s.poolSnapshot())
	s.NoFileExists(filepath.Join(s.layout.Dir(), keySecretName))
}

func (s *StoreSuite) TestMissingSecretWithExistingKeysIsRefused() {
	for label, name := range map[string]string{
		"current record": s.keyFile("current"),
		"non-temp entry": ".tmp-foreign",
	} {
		s.Run(label, func() {
			data := s.keyJSON(s.keyDigest("current"), reservedID, s.clock)
			s.Require().NoError(s.store.keys.WriteFile(name, []byte(data), fileMode))
			s.Require().NoError(s.lock.root.Remove(keySecretName))
			defer func() {
				s.Require().NoError(s.store.keys.Remove(name))
				s.Require().NoError(s.lock.root.WriteFile(keySecretName, s.store.secret, fileMode))
			}()
			before := s.poolSnapshot()
			s.assertOpenRefusesKeyLayout(name)
			s.Equal(before, s.poolSnapshot())
			s.NoFileExists(filepath.Join(s.layout.Dir(), keySecretName))
		})
	}
}

func (s *StoreSuite) TestEmptyKeysWithoutSecretCreatesOwnerOnlySecret() {
	root := s.lock.root
	s.Require().NoError(root.Remove(keySecretName))
	s.Require().NoError(s.store.keys.WriteFile(".tmp-9", nil, fileMode))
	s.store = s.open()
	s.Empty(dirNames(s, s.layout.KeysDir()))
	info, err := root.Stat(keySecretName)
	s.Require().NoError(err)
	s.Equal(os.FileMode(0o600), info.Mode().Perm())
	s.Equal(int64(32), info.Size())
}

func (s *StoreSuite) writePlainHashRecord() string {
	hash := fmt.Sprintf("%x", sha256.Sum256([]byte(canaryKey)))
	stamp, err := s.clock.MarshalJSON()
	s.Require().NoError(err)
	data := fmt.Sprintf(`{"v":1,"hash":%q,"session":%q,"created":%s}`, hash, reservedID, stamp)
	name := fileName(hash)
	s.Require().NoError(s.store.keys.WriteFile(name, []byte(data), fileMode))
	return name
}

func (s *StoreSuite) assertOpenRefusesKeyLayout(name string) {
	got, err := OpenStore(s.dir, storePool, s.lock, Limits{MaxConcurrent: 1})
	s.assertKeyLayoutError(err, name)
	s.Nil(got)
}

func (s *StoreSuite) assertKeyLayoutError(err error, name string) {
	const guidance = "pool store uses the old key layout or is missing key-secret; " +
		"remove the keys/ directory after confirming no session still needs its idempotency key, then restart the pool"
	s.Require().ErrorIs(err, ErrKeyLayout)
	s.EqualError(err, fmt.Sprintf("keys: %q: %s", name, guidance))
	s.NotContains(err.Error(), canaryKey)
}

func (s *StoreSuite) TestPruneSessionsKeepsAnyRemainingKeyReference() {
	deleted := s.admit("still referenced").Session
	deleted = s.move(deleted.ID, StateQueued, StateReclaiming, StateDeleted)
	s.clock = s.clock.Add(KeyRetention)

	s.Require().NoError(s.store.pruneSessions([]Session{deleted}))
	got, err := s.store.Load(deleted.ID)
	s.Require().NoError(err)
	s.Equal(deleted, got)
}

func (s *StoreSuite) TestPruneAfterKeysResetRemovesYoungDeletedSession() {
	queued := s.admit("reset").Session
	deleted := s.move(queued.ID, StateQueued, StateReclaiming, StateDeleted)
	s.Require().NoError(s.store.Close())
	s.Require().NoError(os.Remove(filepath.Join(s.layout.KeysDir(), s.keyFile("reset"))))
	s.Require().NoError(os.Remove(s.layout.KeysDir()))
	s.store = s.open()
	removed, err := s.store.PruneKeys()
	s.Require().NoError(err)
	s.Zero(removed)
	_, err = s.store.Load(deleted.ID)
	s.ErrorIs(err, ErrNotFound)
}

func (s *StoreSuite) TestPruneKeepsDeletedSessionUntilItsKeyExpires() {
	queued := s.admit("retained").Session
	deleted := s.move(queued.ID, StateQueued, StateReclaiming, StateDeleted)
	s.clock = deleted.Updated.Add(KeyRetention - time.Nanosecond)
	removed, err := s.store.PruneKeys()
	s.Require().NoError(err)
	s.Zero(removed)
	got, err := s.store.Load(deleted.ID)
	s.Require().NoError(err)
	s.Equal(deleted, got)

	s.clock = s.clock.Add(time.Nanosecond)
	removed, err = s.store.PruneKeys()
	s.Require().NoError(err)
	s.Equal(1, removed)
	_, err = s.store.Load(deleted.ID)
	s.ErrorIs(err, ErrNotFound)
}
