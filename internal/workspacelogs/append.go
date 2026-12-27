package workspacelogs

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
)

// AppendResult reports what an Append call persisted.
type AppendResult struct {
	// Accepted is the highest contiguous sequence persisted for the producer.
	// Acknowledge this value, never a higher one.
	Accepted   uint64
	Written    int
	Duplicates int
	Elided     int
}

// Append persists a batch of records from one producer. Records at or below
// the producer's last persisted sequence are duplicates and are skipped, so a
// retransmitted batch never repeats output. A batch that skips ahead of the
// next expected sequence returns ErrSequenceGap with Accepted unchanged.
func (s *Store) Append(records []Record) (AppendResult, error) {
	if len(records) == 0 {
		return AppendResult{}, nil
	}
	if err := validateBatch(records); err != nil {
		return AppendResult{}, err
	}
	dir, err := s.prepareProducer(&records[0])
	if err != nil {
		return AppendResult{}, err
	}

	var res AppendResult
	lockErr := s.withStoreLock(true, func() error {
		appendErr := withLock(filepath.Join(dir, appendLock), func() error {
			var err error
			res, _, err = s.appendLocked(dir, records)
			return err
		})
		return appendErr
	})

	return res, lockErr
}

// prepareProducer makes sure the producer is registered (a mirrored producer
// may introduce itself) and returns its directory.
func (s *Store) prepareProducer(first *Record) (string, error) {
	m, err := s.Manifest(first.RunID)
	if err != nil {
		return "", err
	}
	if m.producer(first.ProducerID) < 0 {
		if err = s.registerFromFirstRecord(first); err != nil {
			return "", err
		}
	}
	if err = s.ensureDir(runsDirName, first.RunID, producersDir, first.ProducerID); err != nil {
		return "", err
	}

	return s.producerDir(first.RunID, first.ProducerID)
}

func validateBatch(records []Record) error {
	first := records[0]
	for i := range records {
		rec := &records[i]
		if err := rec.Validate(); err != nil {
			return err
		}
		if rec.RunID != first.RunID || rec.ProducerID != first.ProducerID {
			return fmt.Errorf("%w: batch mixes runs or producers", ErrInvalidRecord)
		}
		if rec.Sequence != first.Sequence+uint64(i) {
			return fmt.Errorf("%w: batch sequences are not contiguous", ErrInvalidRecord)
		}
	}

	return nil
}

func (s *Store) appendLocked(dir string, records []Record) (AppendResult, []Record, error) {
	t, err := s.loadTail(dir)
	if err != nil {
		return AppendResult{}, nil, err
	}
	w, err := s.newBatchWriter(dir, t)
	if err != nil {
		return AppendResult{}, nil, err
	}
	defer w.close()

	res := AppendResult{Accepted: t.lastSeq}
	var applied []Record
	for i := range records {
		rec := records[i]
		switch {
		case rec.Sequence <= w.t.lastSeq:
			res.Duplicates++

			continue
		case rec.Sequence != w.t.lastSeq+1:
			return res, applied, fmt.Errorf(
				"%w: expected %d, got %d",
				ErrSequenceGap,
				w.t.lastSeq+1,
				rec.Sequence,
			)
		}
		stored, writeErr := w.write(rec)
		// A non-zero sequence means the record is committed in the segment,
		// even when the call failed afterwards.
		if stored.Sequence != 0 {
			res.Accepted, res.Written = stored.Sequence, res.Written+1
			if stored.Elided {
				res.Elided++
			}
			applied = append(applied, stored)
		}
		if writeErr != nil {
			return res, applied, writeErr
		}
	}
	s.rememberTail(dir, w.t)

	return res, applied, nil
}

func (s *Store) newBatchWriter(dir string, t tail) (*batchWriter, error) {
	runDir := filepath.Dir(filepath.Dir(dir))
	m, err := s.readManifest(runDir)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(filepath.Join(runDir, manifestName))
	if err != nil {
		return nil, fmt.Errorf("stat run manifest: %w", err)
	}
	runID := filepath.Base(runDir)
	w := &batchWriter{
		dir:          dir,
		manifest:     m,
		manifestSize: info.Size(),
		t:            t,
		runBytes:     s.usage.Runs[runID],
		storeBytes:   s.usage.Total,
		store:        s,
		runID:        runID,
		maxRunBytes:  s.maxRunBytes,
	}
	if err = w.healManifest(); err != nil {
		return nil, err
	}

	return w, nil
}

// tailSynced reports whether this process left the producer at exactly t after a
// complete batch, so every committed record already reached the manifest.
func (s *Store) tailSynced(dir string, t tail) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cached, ok := s.tails[dir]

	return ok && cached == t
}

// healManifest applies committed records the manifest has not recorded. A failed
// manifest write leaves its line committed, and a retry of that sequence is a
// duplicate, so the segments are the only source of the pending effect. This
// also covers a restart. The manifest records the last applied sequence per
// producer; an absent value replays the whole producer once.
func (w *batchWriter) healManifest() error {
	producerID := filepath.Base(w.dir)
	i := w.pendingProducer(producerID)
	if i < 0 {
		return nil
	}
	next, err := cloneManifest(w.manifest)
	if err != nil {
		return err
	}
	err = replaySegments(w.dir, w.manifest.Producers[i].AppliedSeq, w.t.lastSeq, next.apply)
	if err != nil {
		return err
	}
	changed, err := manifestDiffers(w.manifest, next)
	if err != nil || !changed {
		return err
	}
	next.markApplied(producerID, w.t.lastSeq)
	next.refreshCapture()
	next.UpdatedAt = w.store.now().UTC()

	return w.rewriteManifest(next)
}

// pendingProducer returns the manifest index of producerID when committed
// records are ahead of its applied sequence, or -1 when nothing is pending.
func (w *batchWriter) pendingProducer(producerID string) int {
	if w.t.lastSeq == 0 || w.store.tailSynced(w.dir, w.t) {
		return -1
	}
	i := w.manifest.producer(producerID)
	if i < 0 || w.manifest.Producers[i].AppliedSeq >= w.t.lastSeq {
		return -1
	}

	return i
}

func manifestDiffers(a, b *RunManifest) (bool, error) {
	left, err := json.Marshal(a)
	if err != nil {
		return false, err
	}
	right, err := json.Marshal(b)
	if err != nil {
		return false, err
	}

	return !bytes.Equal(left, right), nil
}

// rewriteManifest replaces the manifest during recovery. It may use the
// metadata reserve but never passes the run or store limit.
func (w *batchWriter) rewriteManifest(next *RunManifest) error {
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	growth := int64(len(data)) - w.manifestSize
	if growth > 0 {
		w.reclaim(growth + metadataReserve)
		if w.runBytes+growth > w.maxRunBytes || w.storeBytes+growth > MaxStoreBytes {
			return ErrCapacity
		}
	}
	if err = w.store.writeManifest(filepath.Dir(filepath.Dir(w.dir)), next); err != nil {
		return err
	}
	w.manifest, w.manifestSize = next, int64(len(data))
	w.runBytes += growth
	w.storeBytes += growth

	return nil
}

// replaySegments calls fn for each committed record with a sequence in
// (after, last], in order.
func replaySegments(dir string, after, last uint64, fn func(rec *Record)) error {
	segs, err := listSegments(dir)
	if err != nil {
		return err
	}
	for i, seg := range segs {
		// A later segment that starts at or below after+1 holds everything past this one.
		if i+1 < len(segs) && segs[i+1].first <= after+1 {
			continue
		}
		err = scanSegment(filepath.Join(dir, seg.name), func(rec *Record) bool {
			if inReplayRange(rec, after, last) {
				fn(rec)
			}

			return true
		})
		if err != nil {
			return err
		}
	}

	return nil
}

func inReplayRange(rec *Record, after, last uint64) bool {
	return rec != nil && rec.Sequence > after && rec.Sequence <= last
}

func cloneManifest(m *RunManifest) (*RunManifest, error) {
	data, err := json.Marshal(m)
	if err != nil {
		return nil, err
	}
	var next RunManifest
	if err = json.Unmarshal(data, &next); err != nil {
		return nil, err
	}

	return &next, nil
}

// batchWriter appends encoded lines to the producer's current segment.
type batchWriter struct {
	dir          string
	store        *Store
	runID        string
	manifest     *RunManifest
	manifestSize int64
	pending      *RunManifest
	pendingSize  int64
	t            tail
	runBytes     int64
	storeBytes   int64
	maxRunBytes  int64
	f            *os.File
}

func (w *batchWriter) write(rec Record) (Record, error) {
	line, stored, err := w.encode(rec)
	if err != nil {
		return Record{}, err
	}
	if err = w.openFor(stored.Sequence, int64(len(line))); err != nil {
		return Record{}, err
	}
	if _, err = w.f.Write(line); err != nil {
		return Record{}, fmt.Errorf("write record: %w", err)
	}
	w.t.size += int64(len(line))
	w.t.lastSeq = stored.Sequence
	w.runBytes += int64(len(line))
	w.storeBytes += int64(len(line))
	w.store.usage.add(w.runID, int64(len(line)))
	if w.pending != nil {
		old := w.manifestSize
		runDir := filepath.Dir(filepath.Dir(w.dir))
		if err := w.store.writeManifest(runDir, w.pending); err != nil {
			// A peer may already have read the line, so it is never rolled
			// back. Report it so the caller acknowledges it. The next append
			// replays its manifest effect from the segment.

			return stored, err
		}
		w.manifest, w.manifestSize = w.pending, w.pendingSize
		w.runBytes += w.manifestSize - old
		w.storeBytes += w.manifestSize - old
	}

	return stored, nil
}

// encode returns the stored line. Output that would push the run past its
// budget keeps its sequence and byte count but loses its text.
func (w *batchWriter) encode(rec Record) ([]byte, Record, error) {
	w.pending = nil
	if rec.Kind == KindOutput && rec.Bytes == 0 {
		rec.Bytes = len(rec.Text)
	}
	line, err := marshalLine(rec)
	if err != nil {
		return nil, Record{}, err
	}
	if rec.Kind == KindOutput {
		return w.fitOutput(line, rec)
	}
	if len(line) > MaxMetadataBytes {
		return nil, Record{}, fmt.Errorf(
			"%w: metadata record exceeds %d bytes",
			ErrInvalidRecord,
			MaxMetadataBytes,
		)
	}

	return w.checkCapacity(line, rec)
}

func (w *batchWriter) fitOutput(line []byte, rec Record) ([]byte, Record, error) {
	growth, err := w.manifestGrowth(rec)
	if err != nil {
		return nil, Record{}, err
	}
	if !w.outputFits(int64(len(line)) + growth) {
		rec.Text, rec.Elided = "", true
		var err error
		if line, err = marshalLine(rec); err != nil {
			return nil, Record{}, err
		}
		growth, err = w.manifestGrowth(rec)
		if err != nil {
			return nil, Record{}, err
		}
		if w.runBytes+int64(len(line))+growth > w.maxRunBytes-finalStateReserve ||
			w.storeBytes+int64(len(line))+growth > MaxStoreBytes-finalStateReserve {
			return nil, Record{}, ErrCapacity
		}
	}

	return w.checkCapacity(line, rec)
}

// outputFits reports whether n bytes of output leave the metadata reserve
// intact. Old runs are reclaimed only when the store limit is what blocks.
func (w *batchWriter) outputFits(n int64) bool {
	if w.runBytes+n > w.maxRunBytes-metadataReserve {
		return false
	}
	w.reclaim(n + metadataReserve)

	return w.storeBytes+n <= MaxStoreBytes-metadataReserve
}

func (w *batchWriter) checkCapacity(line []byte, rec Record) ([]byte, Record, error) {
	growth, err := w.manifestGrowth(rec)
	if err != nil {
		return nil, Record{}, err
	}
	w.reclaim(int64(len(line)) + growth)
	if w.runBytes+int64(len(line))+growth > w.maxRunBytes ||
		w.storeBytes+int64(len(line))+growth > MaxStoreBytes {
		return nil, Record{}, ErrCapacity
	}

	return line, rec, nil
}

func (w *batchWriter) manifestGrowth(rec Record) (int64, error) {
	w.pending = nil
	if rec.Kind != KindProducer && rec.Kind != KindCapture && !rec.Elided {
		return 0, nil
	}
	next, err := cloneManifest(w.manifest)
	if err != nil {
		return 0, err
	}
	next.apply(&rec)
	next.markApplied(rec.ProducerID, rec.Sequence)
	next.refreshCapture()
	next.UpdatedAt = w.store.now().UTC()
	data, err := json.Marshal(next)
	if err != nil {
		return 0, err
	}
	w.pending, w.pendingSize = next, int64(len(data))
	return w.pendingSize - w.manifestSize, nil
}

func (w *batchWriter) reclaim(required int64) {
	if w.storeBytes+required <= MaxStoreBytes {
		return
	}
	runs := w.store.loadRuns()
	for i := len(runs) - 1; i >= 0 && w.storeBytes+required > MaxStoreBytes; i-- {
		r := runs[i]
		if r.manifest.RunID == w.runID || r.manifest.Active() {
			continue
		}
		r.bytes = w.store.usage.Runs[r.manifest.RunID]
		if w.store.remove(r) {
			w.storeBytes -= r.bytes
		}
	}
}

func marshalLine(rec Record) ([]byte, error) {
	line, err := json.Marshal(rec)
	if err != nil {
		return nil, fmt.Errorf("encode record: %w", err)
	}

	return append(line, '\n'), nil
}

// openFor makes sure the open segment can take n more bytes, rolling to a new
// segment named after the record's sequence when it cannot.
func (w *batchWriter) openFor(seq uint64, n int64) error {
	if w.f != nil && w.t.size+n <= MaxSegmentBytes {
		return nil
	}
	if w.f == nil && w.t.name != "" && w.t.size+n <= MaxSegmentBytes {
		return w.open(w.t.name)
	}
	w.close()
	w.t.name, w.t.size = segmentName(seq), 0

	return w.open(w.t.name)
}

func (w *batchWriter) open(name string) error {
	path := filepath.Join(w.dir, name)
	if err := checkRegular(path); err != nil {
		return err
	}
	//nolint:gosec // path is built from validated IDs and a generated segment name
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, filePerm)
	if err != nil {
		return fmt.Errorf("open segment: %w", err)
	}
	w.f = f

	return nil
}

func (w *batchWriter) close() {
	if w.f != nil {
		_ = w.f.Close()
		w.f = nil
	}
}

func (m *RunManifest) apply(rec *Record) {
	switch {
	case rec.Elided:
		m.addCondition(ConditionCapacity)
	case rec.Kind == KindCapture:
		m.addCondition(rec.Condition)
	case rec.Kind == KindProducer && rec.ChildProducerID != "":
		m.applyChild(rec)
	case rec.Kind == KindProducer:
		m.applyOwn(rec)
	}
}

// applyOwn applies a producer's report about itself.
func (m *RunManifest) applyOwn(rec *Record) {
	if i := m.producer(rec.ProducerID); i >= 0 && rec.ProducerState != "" {
		m.Producers[i].advance(rec.ProducerState)
	}
	if i := m.producer(rec.ProducerID); i >= 0 && rec.DiscoverySealed {
		m.Producers[i].Sealed = true
	}
	m.refreshDiscoverySealed()
	if rec.ProducerState == ProducerUnavailable {
		m.addCondition(ConditionSourceUnavailable)
	}
}

// applyChild registers a reserved child or moves a known child to the state the
// parent reports for it. Only the child's own parent may move it.
func (m *RunManifest) applyChild(rec *Record) {
	switch i := m.producer(rec.ChildProducerID); {
	case i >= 0:
		if m.Producers[i].ParentProducerID == rec.ProducerID {
			m.Producers[i].advance(rec.ProducerState)
		}
	case len(m.Producers) < MaxProducers:
		m.Producers = append(m.Producers, ProducerRef{
			ProducerID: rec.ChildProducerID, ParentProducerID: rec.ProducerID,
			State: rec.ProducerState, Location: rec.Location,
		})
	default:
		m.addCondition(ConditionProducerCap)
	}
	if rec.ProducerState == ProducerUnavailable {
		m.addCondition(ConditionSourceUnavailable)
	}
}

func (m *RunManifest) markApplied(producerID string, seq uint64) {
	if i := m.producer(producerID); i >= 0 {
		m.Producers[i].AppliedSeq = max(m.Producers[i].AppliedSeq, seq)
	}
}

func (p *ProducerRef) advance(next ProducerState) {
	if next.rank() > p.State.rank() {
		p.State = next
	}
}

func (s ProducerState) rank() int {
	switch s {
	case ProducerReserved:
		return 1
	case ProducerRunning:
		return 2
	case ProducerTerminal, ProducerUnavailable:
		return 3
	default:
		return 0
	}
}

// registerFromFirstRecord lets a mirrored producer introduce itself: only the
// producer's own first record (sequence 1, state running or reserved) may.
func (s *Store) registerFromFirstRecord(rec *Record) error {
	if rec.Kind != KindProducer || rec.Sequence != 1 || rec.ChildProducerID != "" {
		return fmt.Errorf("%w: producer is not registered", ErrNotFound)
	}

	return s.RegisterProducer(rec.RunID, ProducerRef{
		ProducerID: rec.ProducerID, ParentProducerID: rec.ParentProducerID,
		State: ProducerRunning, Location: rec.Location,
	})
}

func (m *RunManifest) refreshDiscoverySealed() {
	if m.DiscoverySealed || len(m.Producers) == 0 {
		return
	}
	for _, p := range m.Producers {
		if p.ParentProducerID == "" && !p.Sealed {
			return
		}
	}
	m.DiscoverySealed = true
}
