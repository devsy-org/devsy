package session

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"math"
	"os"
	"strings"
	"time"

	"github.com/devsy-org/devsy/pkg/pool/poolconfig"
)

// ErrPoolFull means admission can be retried after capacity is freed.
var ErrPoolFull = errors.New("pool full")

var (
	errInvalidLimits = errors.New("pool limits require MaxConcurrent >= 1 and MaxQueued >= 0")
	errSeqExhausted  = errors.New("session admission sequence exhausted")
)

// Limits bounds active sessions and total admissions. It comes from config
// when opening a Store.
type Limits struct {
	MaxConcurrent int
	MaxQueued     int
}

// Limits returns the immutable admission limits for this store.
func (s *Store) Limits() Limits { return s.limits }

// LimitsFrom takes the store limits from the pool capacity config.
func LimitsFrom(c poolconfig.Capacity) Limits {
	return Limits{MaxConcurrent: c.MaxConcurrent, MaxQueued: c.MaxQueued}
}

func (l Limits) validate() error {
	if l.MaxConcurrent < 1 || l.MaxQueued < 0 {
		return errInvalidLimits
	}
	return nil
}

// Admission is a queued session or the session already associated with a key.
type Admission struct {
	Session  Session
	Existing bool
}

// Admit returns the session for key, or reserves a queued session if there
// is capacity. An unfinished reservation is completed with its original ID.
func (s *Store) Admit(key string) (Admission, error) {
	unlock, err := s.hold()
	if err != nil {
		return Admission{}, err
	}
	defer unlock()
	hash, err := s.hashKey(key)
	if err != nil {
		return Admission{}, err
	}
	if _, err := s.capacity(); err != nil {
		return Admission{}, err
	}
	records, err := s.keyRecords()
	if err != nil {
		return Admission{}, err
	}
	now := s.now().UTC()
	for _, record := range records {
		if record.Hash == hash {
			return s.retryAdmission(record, now, records)
		}
	}
	return s.reserve(keyRecord{Hash: hash}, now, records)
}

func (s *Store) retryAdmission(
	record keyRecord,
	now time.Time,
	records []keyRecord,
) (Admission, error) {
	sess, expired, err := s.keySession(record, now)
	var seq uint64
	switch {
	case err != nil:
		return Admission{}, err
	case expired:
		return s.reserve(record, now, records)
	case sess.ID == "":
		seq, err = s.admissionSeq()
		if err != nil {
			return Admission{}, err
		}
	}
	// A failed directory sync can leave a visible, non-durable entry.
	if err := syncRoot(s.keys); err != nil {
		return Admission{}, err
	}
	if sess.ID == "" {
		sess, err = s.createQueued(record.Session, now, seq)
	} else {
		err = syncRoot(s.root)
	}
	if err != nil {
		return Admission{}, err
	}
	return Admission{Session: sess, Existing: true}, nil
}

func (s *Store) reserve(previous keyRecord, now time.Time, records []keyRecord) (Admission, error) {
	seq, err := s.admissionSeq()
	if err != nil {
		return Admission{}, err
	}
	id, err := s.freshID(records)
	if err != nil {
		return Admission{}, err
	}
	// The key must survive a crash before the session is published.
	record := keyRecord{V: keySchemaVersion, Hash: previous.Hash, Session: id, Created: now}
	if err := s.writeKey(record, previous.Session != ""); err != nil {
		return Admission{}, err
	}
	sess, err := s.createQueued(id, now, seq)
	return Admission{Session: sess}, err
}

func (s *Store) admissionSeq() (uint64, error) {
	stats := s.lock.capacity.stats
	active := s.activeAfterRemoval(stats.active)
	if uint(active+stats.queued) >= uint(s.limits.MaxConcurrent)+uint(s.limits.MaxQueued) {
		return 0, ErrPoolFull
	}
	return stats.nextSeq()
}

// Promote starts the first queued session in admission order if an active slot is free.
func (s *Store) Promote() (Session, bool, error) {
	unlock, err := s.hold()
	if err != nil {
		return Session{}, false, err
	}
	defer unlock()
	stats, err := s.capacity()
	if err != nil {
		return Session{}, false, err
	}
	if s.activeAfterRemoval(stats.active) >= s.limits.MaxConcurrent || stats.queued == 0 {
		return Session{}, false, nil
	}
	next, err := s.transition(stats.oldest.ID, StateQueued, StateSpawning, "")
	return next, err == nil, err
}

// RememberRemoval keeps an audited provider removal in memory when its Deleted write fails.
func (s *Store) RememberRemoval(cur Session) {
	s.lock.mu.Lock()
	defer s.lock.mu.Unlock()
	s.lock.removed[cur.ID] = cur
}

func (s *Store) activeAfterRemoval(active int) int {
	for id, proof := range s.lock.removed {
		cur, err := s.load(id)
		if cur.Started && cur.State.canCountReclaimAttempt() &&
			cur.Seq == proof.Seq && cur.Created.Equal(proof.Created) {
			active--
		} else if err == nil || errors.Is(err, ErrNotFound) {
			delete(s.lock.removed, id)
		}
	}
	return active
}

type capacity struct {
	active, queued int
	oldest         Session
	maxSeq         uint64
}

func (c capacity) nextSeq() (uint64, error) {
	if c.maxSeq == math.MaxUint64 {
		return 0, errSeqExhausted
	}
	return c.maxSeq + 1, nil
}

// capacity trusts the index only while the session directory metadata matches
// it. That catches out-of-band adds, removals and replacements as best-effort
// defence in depth. It is not a boundary against a same-user writer that
// ignores the pool lock, which can edit pool state directly anyway.
func (s *Store) capacity() (capacity, error) {
	files, err := s.sessionFiles()
	if err != nil {
		return capacity{}, err
	}
	index := &s.lock.capacity
	if index.dirty || !maps.EqualFunc(index.files, files, sameSessionFile) {
		if err := s.rebuildCapacity(files); err != nil {
			return capacity{}, err
		}
	}
	return index.stats, nil
}

func (s *Store) sessionFiles() (map[string]fs.FileInfo, error) {
	entries, err := recordEntries(s.root, sessionsName)
	if err != nil {
		return nil, err
	}
	files := make(map[string]fs.FileInfo, len(entries))
	for _, entry := range entries {
		info, err := entry.Info()
		if err != nil {
			return nil, fmt.Errorf("stat session %q: %w", entry.Name(), err)
		}
		if !info.Mode().IsRegular() {
			return nil, unexpectedEntry(sessionsName, entry.Name())
		}
		files[entry.Name()] = info
	}
	return files, nil
}

func sameSessionFile(a, b fs.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() &&
		a.Mode() == b.Mode() && a.ModTime().Equal(b.ModTime())
}

func (s *Store) rebuildCapacity(files map[string]fs.FileInfo) error {
	index := capacityIndex{queued: make(map[string]Session), files: files}
	for name := range files {
		sess, err := s.read(strings.TrimSuffix(name, fileExt))
		if err != nil {
			return err
		}
		index.add(sess)
	}
	s.lock.capacity = index
	return nil
}

type capacityIndex struct {
	stats  capacity
	queued map[string]Session
	files  map[string]fs.FileInfo
	dirty  bool
}

func (s *Store) checkIndexedSession(name string) {
	index := &s.lock.capacity
	if index.dirty {
		return
	}
	info, err := s.root.Lstat(name)
	if err != nil || !sameSessionFile(index.files[name], info) {
		index.dirty = true
	}
}

func (s *Store) recordSessionWrite(name string) {
	index := &s.lock.capacity
	if index.dirty {
		return
	}
	info, err := s.root.Lstat(name)
	if err != nil || !info.Mode().IsRegular() {
		index.dirty = true
		return
	}
	index.files[name] = info
}

func (c *capacityIndex) add(sess Session) {
	if c.dirty {
		return
	}
	c.stats.add(sess)
	if sess.State == StateQueued {
		c.queued[sess.ID] = sess
	}
}

func (c *capacityIndex) replace(cur, next Session) {
	if c.dirty {
		return
	}
	var old capacity
	old.add(cur)
	c.stats.active -= old.active
	if cur.State == StateQueued {
		delete(c.queued, cur.ID)
		c.stats.queued--
		if cur.ID == c.stats.oldest.ID {
			c.findOldest()
		}
	}
	c.add(next)
}

func (c *capacityIndex) findOldest() {
	c.stats.oldest = Session{}
	for _, sess := range c.queued {
		if c.stats.oldest.ID == "" || queuedBefore(sess, c.stats.oldest) {
			c.stats.oldest = sess
		}
	}
}

func (c *capacity) add(sess Session) {
	c.maxSeq = max(c.maxSeq, sess.Seq)
	switch sess.State {
	case StateDeleted:
	case StateQueued:
		c.queued++
		if c.queued == 1 || queuedBefore(sess, c.oldest) {
			c.oldest = sess
		}
	default:
		// Legacy records lack Started: count them by state. A legacy reclaiming or
		// orphaned record cannot show whether it ever started, so it takes no slot.
		if sess.Started || sess.State.requiresStarted() {
			c.active++
		}
	}
}

func queuedBefore(a, b Session) bool {
	if a.Seq != b.Seq {
		return a.Seq < b.Seq
	}
	if cmp := a.Created.Compare(b.Created); cmp != 0 {
		return cmp < 0
	}
	return a.ID < b.ID
}
