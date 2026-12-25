package session

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
)

const (
	fileExt      = ".json"
	sessionsName = "sessions"
	keysName     = "keys"
	tempPrefix   = ".tmp-"
	maxFileBytes = 64 << 10
	dirMode      = 0o700
	fileMode     = 0o600
	idAttempts   = 3
	tempAttempts = 10
)

// Errors a caller can test with errors.Is.
var (
	ErrNotFound          = errors.New("session not found")
	ErrExists            = errors.New("session already exists")
	ErrStateConflict     = errors.New("session is not in the expected state")
	ErrIllegalTransition = errors.New("session state transition is not allowed")
	ErrUsePromote        = errors.New("a queued session starts only through Promote")

	errUnexpectedEntry = errors.New("unexpected entry in the record directory")
	errLockNotHeld     = errors.New("the pool lock is not held")
	errForeignLock     = errors.New("the pool lock belongs to another pool directory")
	errNotDirectory    = errors.New("pool path is not a directory")
	errStoreMoved      = errors.New("a record directory is no longer in the pool directory")
	errNotRegular      = errors.New("record path is not a regular file")
	errTooLarge        = fmt.Errorf("record file is longer than %d bytes", maxFileBytes)
)

// Store keeps session and idempotency records in pinned directories and uses
// pool limits from config at open. Writes publish synced files by link or
// rename. Each operation except Close checks the lock and both directories
// under the lock mutex, so reads see whole writes and Release waits for calls.
// Load and List need the live lock; a read-only inspector needs a separate
// path. OpenStore removes regular files named .tmp-<digits> while holding the
// lock. Records with seq, started or attempts are not readable by older code:
// a downgrade fails closed instead of miscounting capacity.
// Older binaries likewise refuse records with unknown end metadata.
type Store struct {
	lock   *Lock
	root   *os.Root
	keys   *os.Root
	pool   string
	now    func() time.Time
	limits Limits
	secret []byte
	onRead func(string)
}

// OpenStore opens or creates the sessions and keys directories of the locked
// pool, validates the key layout, and indexes capacity under the lock. It removes
// regular files named .tmp-<digits> in the pool and record directories. dir
// must be the locked pool's sessions directory. Neither record directory may
// be a symlink. The caller closes the Store.
func OpenStore(dir, pool string, lock *Lock, lim Limits) (*Store, error) {
	if err := checkPlatform(); err != nil {
		return nil, err
	}
	if !poolconfig.ValidPoolName(pool) {
		return nil, errInvalidPool
	}
	unlock, err := lock.hold()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if err := lim.validate(); err != nil {
		return nil, err
	}
	if err := lock.covers(dir, pool); err != nil {
		return nil, err
	}
	return openLockedStore(lock, pool, lim)
}

func openLockedStore(lock *Lock, pool string, lim Limits) (*Store, error) {
	keys, err := openStoreRoot(lock.root, keysName)
	if err != nil {
		return nil, err
	}
	store := &Store{lock: lock, keys: keys, pool: pool, now: time.Now, limits: lim}
	if err := store.prepare(); err != nil {
		_ = keys.Close()
		if store.root != nil {
			_ = store.root.Close()
		}
		return nil, err
	}
	return store, nil
}

// Close releases both directory roots. It does not release the lock.
func (s *Store) Close() error { return errors.Join(s.root.Close(), s.keys.Close()) }

// Load reads one session.
func (s *Store) Load(id string) (Session, error) {
	unlock, err := s.hold()
	if err != nil {
		return Session{}, err
	}
	defer unlock()
	return s.load(id)
}

// List reads every session in ID order. A file that is not a valid session
// stops the listing: the pool cannot tell what state it holds.
func (s *Store) List() ([]Session, error) {
	unlock, err := s.hold()
	if err != nil {
		return nil, err
	}
	defer unlock()
	if _, err := s.keyRecords(); err != nil {
		return nil, err
	}
	return s.list()
}

// Transition moves a session from one state to another. It refuses a move
// from queued to spawning; use Promote for that edge. It also refuses an
// illegal edge or a session that is not in from. On error the file on disk
// is unchanged, except that a failed directory sync
// after the rename may leave the new state on disk. A caller must treat an
// error as "state unknown" and reload, not retry blindly.
func (s *Store) Transition(id string, from, to State, reason string) (Session, error) {
	if from == StateQueued && to == StateSpawning {
		return Session{}, ErrUsePromote
	}
	unlock, err := s.hold()
	if err != nil {
		return Session{}, err
	}
	defer unlock()
	return s.transition(id, from, to, reason)
}

// EndResult holds the end reason and, when available, the agent exit code.
type EndResult struct {
	Reason   string
	ExitCode *int
}

// RecordEnd persists the first end intent without an agent exit code.
func (s *Store) RecordEnd(id, reason string) (Session, error) {
	return s.RecordEndResult(id, EndResult{Reason: reason})
}

// RecordEndResult persists the first end intent without changing the session state.
// As with Transition, reload after a write error before retrying.
func (s *Store) RecordEndResult(id string, result EndResult) (Session, error) {
	unlock, err := s.hold()
	if err != nil {
		return Session{}, err
	}
	defer unlock()
	cur, err := s.load(id)
	if err != nil {
		return Session{}, err
	}
	if cur.EndReason != "" {
		// A previous rename may have succeeded without a directory sync.
		if err := syncRoot(s.root); err != nil {
			return Session{}, err
		}
		return cur, nil
	}
	if !cur.State.canRecordEnd() {
		return Session{}, ErrStateConflict
	}
	if !reasonPattern.MatchString(result.Reason) {
		return Session{}, errInvalidSession
	}
	next := cur
	next.EndReason, next.EndedAt, next.ExitCode = result.Reason, s.now().UTC(), result.ExitCode
	return s.replaceSession(cur, next)
}

// CountReclaimAttempt records one attempt on a reclaiming or orphaned session.
// As with Transition, reload after a write error before retrying.
func (s *Store) CountReclaimAttempt(id string) (Session, error) {
	unlock, err := s.hold()
	if err != nil {
		return Session{}, err
	}
	defer unlock()
	cur, err := s.load(id)
	if err != nil {
		return Session{}, err
	}
	if !cur.State.canCountReclaimAttempt() {
		return Session{}, ErrStateConflict
	}
	next := cur
	next.Attempts++
	next.Updated = s.now().UTC()
	return s.replaceSession(cur, next)
}

func (s *Store) prepare() error {
	secret, err := s.openKeySecret()
	if err != nil {
		return err
	}
	s.secret = secret
	if _, err := s.keyRecords(); err != nil {
		return err
	}
	root, err := openStoreRoot(s.lock.root, sessionsName)
	if err != nil {
		return err
	}
	s.root = root
	for _, dir := range []*os.Root{s.lock.root, s.keys, s.root} {
		if err := removeStrayTemps(dir); err != nil {
			return err
		}
	}
	if err := syncRoot(s.lock.root); err != nil {
		return fmt.Errorf("sync pool directory: %w", err)
	}
	s.lock.capacity.dirty = true
	_, err = s.capacity()
	return err
}

// create writes a queued session without reserving an idempotency key or checking capacity.
// Production requests go through Admit.
func (s *Store) create() (Session, error) {
	unlock, err := s.hold()
	if err != nil {
		return Session{}, err
	}
	defer unlock()
	records, err := s.keyRecords()
	if err != nil {
		return Session{}, err
	}
	id, err := s.freshID(records)
	if err != nil {
		return Session{}, err
	}
	stats, err := s.capacity()
	if err != nil {
		return Session{}, err
	}
	seq, err := stats.nextSeq()
	if err != nil {
		return Session{}, err
	}
	return s.createQueued(id, s.now().UTC(), seq)
}

// freshID picks an ID no session file or key record holds. The key directory
// is synced first, so a record a crash could still restore is never reused.
func (s *Store) freshID(records []keyRecord) (string, error) {
	if err := s.verifyKeySecret(); err != nil {
		return "", err
	}
	if err := syncRoot(s.keys); err != nil {
		return "", err
	}
	reserved := reservedIDs(records)
	for range idAttempts {
		id, err := NewID(s.pool)
		if err != nil {
			return "", err
		}
		if _, held := reserved[id]; held {
			continue
		}
		_, err = s.root.Lstat(fileName(id))
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return id, nil
		case err != nil:
			return "", fmt.Errorf("check session ID: %w", err)
		}
	}
	return "", ErrExists
}

func reservedIDs(records []keyRecord) map[string]struct{} {
	reserved := make(map[string]struct{}, len(records))
	for _, record := range records {
		reserved[record.Session] = struct{}{}
	}
	return reserved
}

func (s *Store) createQueued(id string, now time.Time, seq uint64) (Session, error) {
	sess := Session{
		V: schemaVersion, ID: id, Pool: s.pool, State: StateQueued,
		Created: now, Updated: now, Seq: seq,
	}
	data, err := encode(sess)
	if err != nil {
		return Session{}, err
	}
	if err := publish(s.root, fileName(id), data); err != nil {
		s.lock.capacity.dirty = true
		return Session{}, err
	}
	s.lock.capacity.add(sess)
	s.recordSessionWrite(fileName(id))
	return sess, nil
}

func (s *Store) list() ([]Session, error) {
	names, err := recordNames(s.root, sessionsName)
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	var out []Session
	for _, name := range names {
		sess, err := s.read(strings.TrimSuffix(name, fileExt))
		if err != nil {
			return nil, err
		}
		out = append(out, sess)
	}
	return out, nil
}

func (s *Store) transition(id string, from, to State, reason string) (Session, error) {
	if !CanTransition(from, to) {
		return Session{}, ErrIllegalTransition
	}
	cur, err := s.load(id)
	if err != nil {
		return Session{}, err
	}
	if transitionConflicts(cur, from, to) {
		return Session{}, ErrStateConflict
	}
	return s.replaceSession(cur, s.advanceSession(cur, from, to, reason))
}

func transitionConflicts(cur Session, from, to State) bool {
	return cur.State != from || (cur.EndReason != "" && !to.afterEnd())
}

func (s *Store) advanceSession(cur Session, from, to State, reason string) Session {
	next := cur
	next.State, next.Reason, next.Updated = to, reason, s.now().UTC()
	if from.requiresStarted() || (from == StateQueued && to == StateSpawning) {
		next.Started = true
	}
	return next
}

func (s *Store) replaceSession(cur, next Session) (Session, error) {
	data, err := encode(next)
	if err != nil {
		return Session{}, err
	}
	name := fileName(next.ID)
	index := &s.lock.capacity
	s.checkIndexedSession(name)
	if err := replace(s.root, name, data); err != nil {
		index.dirty = true
		return Session{}, err
	}
	index.replace(cur, next)
	s.recordSessionWrite(name)
	return next, nil
}

// hold takes the lock's mutex and checks both directories. The
// caller runs the returned function when its call is done.
func (s *Store) hold() (func(), error) {
	unlock, err := s.lock.hold()
	if err != nil {
		return nil, err
	}
	if !inPool(s.lock.root, s.root, sessionsName) || !inPool(s.lock.root, s.keys, keysName) {
		unlock()
		return nil, errStoreMoved
	}
	return unlock, nil
}

func (s *Store) load(id string) (Session, error) {
	if !ValidID(id) {
		return Session{}, errInvalidID
	}
	return s.read(id)
}

func fileName(id string) string { return id + fileExt }

func (s *Store) read(id string) (Session, error) {
	if s.onRead != nil {
		s.onRead(id)
	}
	data, err := readRegular(s.root, fileName(id))
	if err != nil {
		return Session{}, err
	}
	sess, err := decode(data)
	if err != nil || sess.ID != id || sess.Pool != s.pool {
		return Session{}, fmt.Errorf("%w: %s", errInvalidSession, fileName(id))
	}
	return sess, nil
}
