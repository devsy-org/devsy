package session

import (
	"bytes"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// KeyRetention is how long a key remains usable after deletion or an
// incomplete reservation.
const KeyRetention = 24 * time.Hour

const (
	keySecretName         = "key-secret"
	keySecretSize         = 32
	keySchemaVersion      = 2
	plainKeySchemaVersion = 1
)

// ErrInvalidKey means the supplied idempotency key is not valid.
var ErrInvalidKey = errors.New("invalid idempotency key")

// ErrKeyLayout means a plain-hash record was found or the pool secret is unavailable or changed.
var ErrKeyLayout = errors.New("pool store uses the old key layout or is missing key-secret; " +
	"remove the keys/ directory after confirming no session still needs its idempotency key, then restart the pool")

var (
	errInvalidKeyRecord = errors.New("invalid idempotency key record")
	hashPattern         = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

type keyRecord struct {
	V       int       `json:"v"`
	Hash    string    `json:"hash"`
	Session string    `json:"session"`
	Created time.Time `json:"created"`
}

func (s *Store) openKeySecret() ([]byte, error) {
	secret, err := s.readKeySecret()
	if errors.Is(err, ErrNotFound) {
		return createKeySecret(s.lock.root, s.keys)
	}
	return secret, err
}

func (s *Store) readKeySecret() ([]byte, error) {
	secret, err := readRegularMode(s.lock.root, keySecretName, fileMode)
	if err != nil {
		return nil, fmt.Errorf("read pool key secret %q: %w", keySecretName, err)
	}
	if len(secret) != keySecretSize {
		return nil, fmt.Errorf(
			"pool key secret %q must contain exactly %d bytes",
			keySecretName,
			keySecretSize,
		)
	}
	return secret, nil
}

func (s *Store) verifyKeySecret() error {
	secret, err := s.readKeySecret()
	if err != nil {
		return fmt.Errorf("%w: %v", ErrKeyLayout, err)
	}
	if !hmac.Equal(secret, s.secret) {
		return fmt.Errorf("%q changed while the pool was open: %w", keySecretName, ErrKeyLayout)
	}
	return nil
}

func createKeySecret(pool, keys *os.Root) ([]byte, error) {
	list, err := entries(keys)
	if err != nil {
		return nil, err
	}
	for _, entry := range list {
		if !isTemp(entry) {
			return nil, keyLayoutError(entry.Name())
		}
	}
	secret := make([]byte, keySecretSize)
	if _, err := rand.Read(secret); err != nil {
		return nil, fmt.Errorf("generate pool key secret: %w", err)
	}
	if err := publish(pool, keySecretName, secret); err != nil {
		return nil, fmt.Errorf("publish pool key secret: %w", err)
	}
	return secret, nil
}

func keyLayoutError(name string) error {
	return fmt.Errorf("%s: %q: %w", keysName, name, ErrKeyLayout)
}

func (s *Store) hashKey(key string) (string, error) {
	if key == "" || len(key) > 256 || !utf8.ValidString(key) ||
		strings.ContainsFunc(key, unicode.IsControl) {
		return "", ErrInvalidKey
	}
	if err := s.verifyKeySecret(); err != nil {
		return "", err
	}
	mac := hmac.New(sha256.New, s.secret)
	_, _ = mac.Write([]byte(key))
	return hex.EncodeToString(mac.Sum(nil)), nil
}

func (s *Store) loadKey(hash string) (keyRecord, error) {
	data, err := readRegular(s.keys, fileName(hash))
	if err != nil {
		return keyRecord{}, err
	}
	return decodeKey(data, hash, s.pool)
}

// LookupKey reads a session by its unexpired request key without admitting work.
func (s *Store) LookupKey(key string) (Session, error) {
	unlock, err := s.hold()
	if err != nil {
		return Session{}, err
	}
	defer unlock()
	hash, err := s.hashKey(key)
	if err != nil {
		return Session{}, err
	}
	record, err := s.loadKey(hash)
	if err != nil {
		return Session{}, err
	}
	cur, expired, err := s.keySession(record, s.now())
	if err == nil && (expired || cur.ID == "") {
		return Session{}, ErrNotFound
	}
	return cur, err
}

func decodeKey(data []byte, hash, pool string) (keyRecord, error) {
	var record keyRecord
	if err := json.Unmarshal(data, &record); err != nil {
		return keyRecord{}, errInvalidKeyRecord
	}
	switch record.V {
	case plainKeySchemaVersion:
		return keyRecord{}, keyLayoutError(fileName(hash))
	case keySchemaVersion:
	default:
		return keyRecord{}, errInvalidKeyRecord
	}
	if !record.valid(hash, pool) {
		return keyRecord{}, errInvalidKeyRecord
	}
	canonical, err := json.Marshal(record)
	if err != nil || !bytes.Equal(canonical, data) {
		return keyRecord{}, errInvalidKeyRecord
	}
	return record, nil
}

func (r keyRecord) valid(hash, pool string) bool {
	if r.Hash != hash || r.Created.IsZero() ||
		!hashPattern.MatchString(r.Hash) {
		return false
	}
	prefix := idPrefix + pool + "-"
	return len(r.Session) == len(prefix)+idSuffixLen &&
		strings.HasPrefix(r.Session, prefix) && ValidID(r.Session)
}

func (s *Store) writeKey(record keyRecord, previousSession string) error {
	if err := s.verifyKeySecret(); err != nil {
		return err
	}
	if record.V != keySchemaVersion || !record.valid(record.Hash, s.pool) {
		return errInvalidKeyRecord
	}
	data, err := json.Marshal(record)
	if err != nil {
		return errInvalidKeyRecord
	}
	if previousSession != "" {
		return replace(s.keys, fileName(record.Hash), data)
	}
	return publish(s.keys, fileName(record.Hash), data)
}

func (s *Store) keySession(record keyRecord, now time.Time) (Session, bool, error) {
	sess, err := s.read(record.Session)
	switch {
	case errors.Is(err, ErrNotFound):
		return Session{}, now.Sub(record.Created) >= KeyRetention, nil
	case err != nil:
		return Session{}, false, err
	}
	return sess, sess.State == StateDeleted && now.Sub(sess.Updated) >= KeyRetention, nil
}

// PruneKeys removes expired keys and then unreferenced deleted sessions.
// It returns the number of keys removed.
func (s *Store) PruneKeys() (int, error) {
	unlock, err := s.hold()
	if err != nil {
		return 0, err
	}
	defer unlock()
	now := s.now()
	sessions, err := s.list()
	if err != nil {
		return 0, err
	}
	names, err := s.expiredKeys(now)
	if err != nil {
		return 0, err
	}
	removed, err := s.removeKeys(names)
	if err != nil {
		return removed, err
	}
	return removed, s.pruneSessions(sessions)
}

func (s *Store) removeKeys(names []string) (int, error) {
	for i, name := range names {
		if err := s.keys.Remove(name); err != nil {
			return i, errors.Join(fmt.Errorf("remove key record: %w", err), syncRoot(s.keys))
		}
	}
	return len(names), syncRoot(s.keys)
}

func (s *Store) pruneSessions(sessions []Session) error {
	remaining, err := s.keyRecords()
	if err != nil {
		return err
	}
	referenced := make(map[string]bool, len(remaining))
	for _, record := range remaining {
		referenced[record.Session] = true
	}
	return s.removeDeletedSessions(sessions, referenced)
}

func (s *Store) removeDeletedSessions(
	sessions []Session,
	referenced map[string]bool,
) error {
	var maxSeq uint64
	for _, sess := range sessions {
		if sess.State != StateDeleted || referenced[sess.ID] {
			maxSeq = max(maxSeq, sess.Seq)
			continue
		}
		name := fileName(sess.ID)
		s.checkIndexedSession(name)
		if err := s.root.Remove(name); err != nil {
			s.lock.capacity.dirty = true
			return errors.Join(fmt.Errorf("remove deleted session: %w", err), syncRoot(s.root))
		}
		delete(s.lock.capacity.files, name)
	}
	if err := syncRoot(s.root); err != nil {
		s.lock.capacity.dirty = true
		return err
	}
	// Dropping a deleted session's sequence cannot change the queue order.
	s.lock.capacity.stats.maxSeq = maxSeq
	return nil
}

func (s *Store) expiredKeys(now time.Time) ([]string, error) {
	records, err := s.keyRecords()
	if err != nil {
		return nil, err
	}
	var names []string
	for _, record := range records {
		_, expired, err := s.keySession(record, now)
		if err != nil {
			return nil, err
		}
		if expired {
			names = append(names, fileName(record.Hash))
		}
	}
	return names, nil
}

func (s *Store) keyRecords() ([]keyRecord, error) {
	if err := s.verifyKeySecret(); err != nil {
		return nil, err
	}
	names, err := recordNames(s.keys, keysName)
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	records := make([]keyRecord, 0, len(names))
	for _, name := range names {
		record, err := s.loadNamedKey(name)
		if err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, nil
}

func (s *Store) loadNamedKey(name string) (keyRecord, error) {
	hash, ok := strings.CutSuffix(name, fileExt)
	if !ok || !hashPattern.MatchString(hash) {
		return keyRecord{}, unexpectedEntry(keysName, name)
	}
	record, err := s.loadKey(hash)
	if errors.Is(err, errNotRegular) {
		return keyRecord{}, unexpectedEntry(keysName, name)
	}
	return record, err
}
