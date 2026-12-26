package audit

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"

	"github.com/devsy-org/devsy-signals/envelope"
)

const (
	// tailPrintBytes is how much of a day file, ending at the consumed
	// offset, is hashed to notice a file that was rewritten in place.
	tailPrintBytes = 4096

	// maxIndexKeys bounds the index. A key is 32 bytes, so the cap holds
	// about 20 MiB with map overhead. Past it the index is dropped and every
	// end uses the full scan again until the process restarts.
	maxIndexKeys = 1 << 18

	// maxIndexDays bounds how many day files one lookup may index.
	maxIndexDays = 4
)

var (
	endMarker = []byte(`"` + envelope.AuditSessionEnd + `"`)
	backslash = []byte(`\`)
)

// endKey identifies a session.end record by its event ID and session.
type endKey [sha256.Size]byte

func keyOfEnd(id, session string) endKey {
	return sha256.Sum256([]byte(strconv.Itoa(len(id)) + ":" + id + session))
}

// endKeyOf returns the key of a session.end record. It is the same identity
// the full scan matches on: a string id that appears in the record as written,
// the session.end type, and a session that is a string or absent. A record
// without the type spelled out can still carry it through a JSON escape, so
// only a record with neither the type nor a backslash is skipped unparsed.
func endKeyOf(record []byte) (endKey, bool) {
	if !bytes.Contains(record, endMarker) && !bytes.Contains(record, backslash) {
		return endKey{}, false
	}
	var fields map[string]any
	if json.Unmarshal(record, &fields) != nil {
		return endKey{}, false
	}
	id, session, ok := endIdentity(fields)
	if !ok || !bytes.Contains(record, []byte(id)) {
		return endKey{}, false
	}
	return keyOfEnd(id, session), true
}

func endIdentity(fields map[string]any) (id, session string, ok bool) {
	id, ok = fields["id"].(string)
	if !ok {
		return "", "", false
	}
	if typ, _ := fields["type"].(string); typ != envelope.AuditSessionEnd {
		return "", "", false
	}
	if v, present := fields["session"]; present {
		if session, ok = v.(string); !ok {
			return "", "", false
		}
	}
	return id, session, true
}

// endMatch is the predicate AppendUnique has always used for an end record,
// kept as it was for the full scan the index falls back to.
func endMatch(id, session string) func([]byte) bool {
	raw := []byte(id)
	e := Event{ID: id, Type: envelope.AuditSessionEnd, Session: session}
	return func(record []byte) bool {
		return bytes.Contains(record, raw) && matchesEvent(record, e)
	}
}

// dayIndex is the set of end keys of one day file up to off, the end of its
// last complete record. info and fp tell whether the file is still the one
// that was read: same file, at least off bytes, same bytes just before off,
// and an unchanged modification time when nothing was appended. The files are
// append-only, so a rewrite in place that keeps the last 4 KiB is outside what
// the writers do. It is only noticed when nothing was appended since and the
// modification time moved; whoever can make such a rewrite can already edit
// the log directly. Dedupe assumes only the pool writes these files: a
// session.end removed by such a rewrite is not appended again until a restart
// rebuilds the index from the file. A day file that is not owned by the
// current user, or that group or others can write, is never indexed.
type dayIndex struct {
	info os.FileInfo
	off  int64
	fp   [sha256.Size]byte
	keys map[endKey]struct{}
}

func (d *dayIndex) covers(snap *snapshot) bool {
	if !os.SameFile(d.info, snap.info) || snap.end < d.off {
		return false
	}
	mtime, was := snap.info.ModTime(), d.info.ModTime()
	if mtime.Before(was) || (snap.end == d.off && !mtime.Equal(was)) {
		return false
	}
	p, err := tailPrint(snap.f, d.off)
	return err == nil && p == d.fp
}

func tailPrint(f *os.File, off int64) ([sha256.Size]byte, error) {
	n := min(off, tailPrintBytes)
	buf := make([]byte, n)
	if n > 0 {
		got, err := f.ReadAt(buf, off-n)
		if err != nil && (!errors.Is(err, io.EOF) || int64(got) != n) {
			return [sha256.Size]byte{}, fmt.Errorf("read audit file tail: %w", err)
		}
	}
	return sha256.Sum256(buf), nil
}

// writeMark says where an append landed. A nil info means it could not be
// read back, and the index then learns of the record from the next tail scan.
type writeMark struct {
	info  os.FileInfo
	start int64
	end   int64
	fp    [sha256.Size]byte
}

func (m *writeMark) fill(f *os.File, start, end int64) {
	info, err := f.Stat()
	if err != nil {
		return
	}
	p, err := tailPrint(f, end)
	if err != nil {
		return
	}
	*m = writeMark{info: info, start: start, end: end, fp: p}
}

// EndIndexStats reports what the end index did. Durations and counts only.
type EndIndexStats struct {
	Keys             int
	Rebuilds         uint64
	TailScans        uint64
	Fallbacks        uint64
	LastScannedBytes int64
	LastRebuild      time.Duration
	LastTailScan     time.Duration
}

// endIndex holds the ended-session keys of the recent day files. mu guards it
// and is always taken after the directory lock, never before.
type endIndex struct {
	mu       sync.Mutex
	days     map[string]*dayIndex
	disabled bool
	maxKeys  int
	stats    EndIndexStats
	log      *slog.Logger
	pending  []func(*slog.Logger)
}

type indexRun struct {
	rebuilds    int
	bytes       int64
	rebuildTime time.Duration
	scanTime    time.Duration
}

func (r *indexRun) addScan(scanned int64, took time.Duration) {
	r.bytes += scanned
	r.scanTime += took
}

func (r *indexRun) addRebuild(scanned int64, took time.Duration) {
	r.bytes += scanned
	r.rebuilds++
	r.rebuildTime += took
}

func (x *endIndex) logger() *slog.Logger {
	if x.log == nil {
		x.log = slog.New(slog.DiscardHandler)
	}
	return x.log
}

// logLater queues a log line while mu is held. An entry point takes its own
// lines with takeLogs before it releases the directory lock, then writes them
// with emitLogs after, so a handler that blocks or reads EndIndexStats cannot
// hold either lock and one operation never writes another's lines.
func (x *endIndex) logLater(fn func(*slog.Logger)) {
	x.pending = append(x.pending, fn)
}

func (x *endIndex) takeLogs() []func(*slog.Logger) {
	x.mu.Lock()
	defer x.mu.Unlock()
	fns := x.pending
	x.pending = nil
	return fns
}

func (x *endIndex) emitLogs(fns []func(*slog.Logger)) {
	if len(fns) == 0 {
		return
	}
	x.mu.Lock()
	l := x.logger()
	x.mu.Unlock()
	for _, fn := range fns {
		fn(l)
	}
}

func (x *endIndex) limit() int {
	if x.maxKeys > 0 {
		return x.maxKeys
	}
	return maxIndexKeys
}

func (x *endIndex) total() int {
	n := 0
	for _, d := range x.days {
		n += len(d.keys)
	}
	return n
}

func (x *endIndex) prune(days []string) {
	keep := make(map[string]struct{}, len(days))
	for _, day := range days {
		keep[day] = struct{}{}
	}
	for day := range x.days {
		if _, ok := keep[day]; !ok {
			delete(x.days, day)
		}
	}
}

// catchUp brings one day up to the end of its last complete record. It reads
// only the bytes after the consumed offset when the file is the one it read
// before, and the whole file otherwise. It reports false on any read error,
// which sends the caller to the full scan.
func (x *endIndex) catchUp(day string, snap *snapshot, run *indexRun) (*dayIndex, bool) {
	if !trustedFile(snap.info) {
		delete(x.days, day)
		return nil, false
	}
	d, rebuilt := x.dayFor(day, snap)
	if !rebuilt && snap.end == d.off {
		return d, true
	}
	began := time.Now()
	from := d.off
	if err := d.consume(snap, x.budget(x.days[day])); err != nil {
		delete(x.days, day)
		if errors.Is(err, errKeyCap) {
			x.disable()
		}
		return nil, false
	}
	x.setDay(day, d)
	record := run.addScan
	if rebuilt {
		record = run.addRebuild
	}
	record(snap.end-from, time.Since(began))
	return d, true
}

// dayFor returns the day to continue from. A day that no longer matches the
// file is dropped before the rebuild budget is worked out, so the old keys and
// the new ones are never held together.
func (x *endIndex) dayFor(day string, snap *snapshot) (d *dayIndex, rebuilt bool) {
	if old := x.days[day]; old != nil && old.covers(snap) {
		return old, false
	}
	delete(x.days, day)
	return &dayIndex{keys: make(map[endKey]struct{})}, true
}

func (x *endIndex) setDay(day string, d *dayIndex) {
	if x.days == nil {
		x.days = make(map[string]*dayIndex)
	}
	x.days[day] = d
}

var errKeyCap = errors.New("end index key cap reached")

// budget is how many keys the day being synced may hold: the cap less the keys
// of the other days. old is the day's current entry, which the sync replaces.
func (x *endIndex) budget(old *dayIndex) int {
	others := x.total()
	if old != nil {
		others -= len(old.keys)
	}
	return x.limit() - others
}

// consume reads the bytes of snap after the consumed offset into the day. It
// stops with errKeyCap as soon as the day would hold more than budget keys.
func (d *dayIndex) consume(snap *snapshot, budget int) error {
	err := eachLine(io.NewSectionReader(snap.f, d.off, snap.end-d.off), func(line []byte) error {
		k, ok := endKeyOf(line)
		if !ok {
			return nil
		}
		if _, seen := d.keys[k]; !seen && len(d.keys) >= budget {
			return errKeyCap
		}
		d.keys[k] = struct{}{}
		return nil
	})
	if err != nil {
		return err
	}
	fp, err := tailPrint(snap.f, snap.end)
	if err != nil {
		return err
	}
	d.info, d.off, d.fp = snap.info, snap.end, fp
	return nil
}

func (x *endIndex) report(run indexRun) {
	x.stats.Keys = x.total()
	x.stats.LastScannedBytes = run.bytes
	switch {
	case run.rebuilds > 0:
		x.stats.Rebuilds++
		x.stats.LastRebuild = run.rebuildTime
		keys := x.stats.Keys
		x.logLater(func(l *slog.Logger) {
			l.Debug("audit end index rebuilt",
				"days", run.rebuilds, "keys", keys, "bytes", run.bytes,
				"duration", run.rebuildTime+run.scanTime)
		})
	case run.bytes > 0:
		x.stats.TailScans++
		x.stats.LastTailScan = run.scanTime
		keys := x.stats.Keys
		x.logLater(func(l *slog.Logger) {
			l.Debug("audit end index caught up",
				"keys", keys, "bytes", run.bytes, "duration", run.scanTime)
		})
	}
}

func (x *endIndex) disable() {
	x.disabled = true
	x.days = nil
	limit := x.limit()
	x.logLater(func(l *slog.Logger) {
		l.Warn("audit end index disabled, using the full scan", "limit", limit)
	})
}

func (x *endIndex) noteFallback() {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.stats.Fallbacks++
}

// noteAppend moves a day forward over the record this process just wrote. It
// only does so when the record landed exactly at the consumed offset, or at
// the start of a file the index had not seen; anything else is left for the
// next catch-up to sort out.
func (x *endIndex) noteAppend(day string, want endKey, m writeMark) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.disabled || m.info == nil {
		return
	}
	d, ok := x.followDay(day, m)
	if !ok {
		return
	}
	if _, seen := d.keys[want]; !seen && x.total() >= x.limit() {
		x.disable()
		return
	}
	d.keys[want] = struct{}{}
	d.info, d.off, d.fp = m.info, m.end, m.fp
}

// followDay returns the day the append at m continues. A day it does not
// continue is dropped, so the next catch-up reads it again.
func (x *endIndex) followDay(day string, m writeMark) (*dayIndex, bool) {
	d := x.days[day]
	switch {
	case d == nil && m.start == 0:
		d = &dayIndex{keys: make(map[endKey]struct{})}
		x.setDay(day, d)
		return d, true
	case d == nil:
		return nil, false
	case d.off != m.start || !os.SameFile(d.info, m.info):
		delete(x.days, day)
		return nil, false
	}
	return d, true
}

// EndIndexStats returns a copy of the end index counters.
func (s *Store) EndIndexStats() EndIndexStats {
	s.ended.mu.Lock()
	defer s.ended.mu.Unlock()
	st := s.ended.stats
	st.Keys = s.ended.total()
	return st
}

// AppendUniqueEnd is AppendUnique for a session.end record identified by its
// event ID and session. It answers from an in-memory set that follows each day
// file, so the lock is held for a stat and a read of the unseen tail instead
// of a scan of every day. Any doubt about the set, such as a rotated or
// truncated file, an unreadable day or a set past its bound, falls back to the
// full scan, which gives the same answer.
func (s *Store) AppendUniqueEnd(record []byte, id, session, fromDay string) error {
	if fromDay != "" && !dayFilePattern.MatchString(fromDay+fileExt) {
		return errInvalidDay
	}
	want := keyOfEnd(id, session)
	var logs []func(*slog.Logger)
	defer func() { s.ended.emitLogs(logs) }()
	return s.withAppendLock(record, func() error {
		defer func() { logs = s.ended.takeLogs() }()
		days, err := s.windowDays(fromDay)
		if err != nil {
			return err
		}
		found, ok, err := s.endFind(days, &want)
		switch {
		case err != nil:
			return err
		case found:
			return s.syncAppendDir()
		case ok:
			return s.appendEnd(record, fromDay)
		}
		s.ended.noteFallback()
		return s.appendUniqueLocked(record, endMatch(id, session), fromDay)
	})
}

// appendEnd writes the record and moves the index over it. The key comes from
// the record as written, which is what a tail scan or a restart would read, so
// a record the scan does not count as an end, such as one that spells the id
// with a JSON escape, is left for the next tail scan to skip.
func (s *Store) appendEnd(record []byte, fromDay string) error {
	day := max(s.now().UTC().Format(dayLayout), fromDay)
	var mark writeMark
	if err := s.appendDayMark(day, record, &mark); err != nil {
		return err
	}
	if key, ok := endKeyOf(record); ok {
		s.ended.noteAppend(day, key, mark)
	}
	return nil
}

func (s *Store) windowDays(fromDay string) ([]string, error) {
	all, err := s.Days()
	if err != nil {
		return nil, err
	}
	var days []string
	for _, day := range all {
		if day >= fromDay {
			days = append(days, day)
		}
	}
	return days, nil
}

// endFind syncs the index with days and looks want up. ok is false when the
// index cannot answer. The caller holds the directory lock, exclusive for an
// append and shared when warming. A nil want only syncs.
func (s *Store) endFind(days []string, want *endKey) (found, ok bool, err error) {
	x := &s.ended
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.disabled || len(days) > maxIndexDays {
		return false, false, nil
	}
	x.prune(days)
	var run indexRun
	found, ok, err = s.endSyncDays(days, want, &run)
	if err != nil || !ok {
		return false, ok, err
	}
	x.report(run)
	return found, true, nil
}

// endSyncDays syncs each day in turn and stops at the first one that holds
// want.
func (s *Store) endSyncDays(
	days []string,
	want *endKey,
	run *indexRun,
) (found, usableAll bool, err error) {
	for _, day := range days {
		hit, usable, err := s.endSyncDay(day, want, run)
		switch {
		case err != nil:
			return false, true, err
		case !usable:
			return false, false, nil
		case hit:
			return true, true, nil
		}
	}
	return false, true, nil
}

func (s *Store) endSyncDay(day string, want *endKey, run *indexRun) (hit, usable bool, err error) {
	snap, err := s.openSnapshotUnlocked(day)
	if err != nil {
		return false, false, nil
	}
	defer func() { _ = snap.f.Close() }()
	d, ok := s.ended.catchUp(day, snap, run)
	if !ok {
		return false, false, nil
	}
	if want == nil {
		return false, true, nil
	}
	if _, present := d.keys[*want]; !present {
		return false, true, nil
	}
	// The matching append may have returned a sync error.
	if err := snap.f.Sync(); err != nil {
		return false, true, fmt.Errorf("audit day %s: sync audit file: %w", day, err)
	}
	return true, true, nil
}

// warmEndIndex builds the index from the last two days. It is best effort:
// when it cannot, the first end builds the index under the append lock.
func (s *Store) warmEndIndex() {
	from := s.now().UTC().AddDate(0, 0, -1).Format(dayLayout)
	days, err := s.windowDays(from)
	if err != nil || len(days) == 0 {
		return
	}
	lock, err := s.newLock()
	if err != nil {
		return
	}
	var logs []func(*slog.Logger)
	defer func() { s.ended.emitLogs(logs) }()
	defer func() { _ = lock.Close() }()
	if acquireShared(lock, s.lockWait) != nil {
		return
	}
	_, _, _ = s.endFind(days, nil)
	logs = s.ended.takeLogs()
}
