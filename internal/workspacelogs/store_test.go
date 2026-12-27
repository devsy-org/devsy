package workspacelogs

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestOpenRejectsRelativeRoot(t *testing.T) {
	_, err := Open(Options{Root: "relative/path"})
	require.ErrorIs(t, err, ErrUnsafePath)
}

func TestCreateRunValidatesAndJoins(t *testing.T) {
	s, _ := newTestStore(t)

	_, err := s.CreateRun(RunSpec{Command: "up"})
	require.ErrorIs(t, err, ErrInvalidRecord)
	_, err = s.CreateRun(RunSpec{RunID: "../../etc", Context: testContext, Command: "up"})
	require.ErrorIs(t, err, ErrInvalidID)

	first, err := s.CreateRun(RunSpec{Context: testContext, Command: "up", TaskID: "t1"})
	require.NoError(t, err)
	assert.Nil(t, first.WorkspaceUID)
	assert.Equal(t, CapturePending, first.CaptureState)

	joined, err := s.CreateRun(RunSpec{RunID: first.RunID, Context: testContext, Command: "up"})
	require.NoError(t, err)
	assert.Equal(t, first.RunID, joined.RunID)

	_, err = s.CreateRun(RunSpec{RunID: first.RunID, Context: "other", Command: "up"})
	require.ErrorIs(t, err, ErrIdentityConflict)
}

func TestBindWorkspaceOnce(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "")

	require.NoError(t, s.BindWorkspace(runID, "uid-1", "ws"))
	require.NoError(t, s.BindWorkspace(runID, "uid-1", "ws"), "same UID is idempotent")
	require.ErrorIs(t, s.BindWorkspace(runID, "uid-2", "ws"), ErrIdentityConflict)

	m, err := s.Manifest(runID)
	require.NoError(t, err)
	require.NotNil(t, m.WorkspaceUID)
	assert.Equal(t, "uid-1", *m.WorkspaceUID)
	assert.Equal(t, "ws", m.WorkspaceIDAtStart)
}

func TestAppendRequiresRegisteredProducer(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "u")

	_, err := s.Append([]Record{newSeq(runID, NewID()).output(NewID(), StreamStdout, "x")})
	require.ErrorIs(t, err, ErrNotFound)
}

func TestAppendDeduplicatesRetransmission(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "u")
	pid := newProducer(t, s, runID)
	seq := newSeq(runID, pid)
	inv := NewID()
	batch := []Record{
		seq.invocation(inv, hookCreate, InvocationRunning),
		seq.output(inv, StreamStdout, "one\n"),
		seq.output(inv, StreamStderr, "two\n"),
	}

	first := mustAppend(t, s, batch...)
	again := mustAppend(t, s, batch...)

	assert.Equal(t, 3, first.Written)
	assert.Equal(t, uint64(3), first.Accepted)
	assert.Equal(t, 3, again.Duplicates)
	assert.Zero(t, again.Written)
	assert.Equal(t, uint64(3), again.Accepted)
	assert.Equal(t, "one\ntwo\n", texts(readAll(t, s, ReadRequest{RunID: runID})))
}

func TestAppendRejectsGapWithoutAdvancing(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "u")
	pid := newProducer(t, s, runID)
	seq := newSeq(runID, pid)
	inv := NewID()
	mustAppend(t, s, seq.output(inv, StreamStdout, "a"))

	seq.next = 5
	res, err := s.Append([]Record{seq.output(inv, StreamStdout, "late")})

	require.ErrorIs(t, err, ErrSequenceGap)
	assert.Equal(t, uint64(1), res.Accepted)
}

func TestAppendRejectsInvalidBatches(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "u")
	pid := newProducer(t, s, runID)
	seq := newSeq(runID, pid)
	inv := NewID()

	tests := map[string][]Record{
		"oversized chunk": {seq.output(inv, StreamStdout, strings.Repeat("a", MaxChunkBytes+1))},
		"bad utf-8":       {seq.output(inv, StreamStdout, "\xff\xfe")},
		"bad stream":      {seq.output(inv, Stream("tty"), "x")},
		"unknown hook":    {seq.invocation(inv, "evilCommand", InvocationRunning)},
		"bad invocation":  {seq.invocation("not-a-uuid", hookCreate, InvocationRunning)},
	}
	for name, batch := range tests {
		t.Run(name, func(t *testing.T) {
			_, err := s.Append(batch)
			require.Error(t, err)
		})
	}

	mixed := []Record{seq.output(inv, StreamStdout, "a"), seq.output(inv, StreamStdout, "b")}
	mixed[1].ProducerID = NewID()
	_, err := s.Append(mixed)
	require.ErrorIs(t, err, ErrInvalidRecord)
}

func TestAppendRollsSegmentsAndReadsAcrossThem(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "u")
	pid := newProducer(t, s, runID)
	seq := newSeq(runID, pid)
	inv := NewID()
	chunk := strings.Repeat("x", MaxChunkBytes)

	var want int
	for range 90 {
		mustAppend(t, s, seq.output(inv, StreamStdout, chunk))
		want += len(chunk)
	}

	dir, err := s.producerDir(runID, pid)
	require.NoError(t, err)
	segs, err := listSegments(dir)
	require.NoError(t, err)
	assert.Greater(t, len(segs), 1, "output past 512 KiB rolls to a new segment")
	assert.Len(t, texts(readAll(t, s, ReadRequest{RunID: runID, Limit: 17})), want)
}

func TestAppendRepairsPartialFinalRecord(t *testing.T) {
	s, clock := newTestStore(t)
	runID := newRun(t, s, "u")
	pid := newProducer(t, s, runID)
	seq := newSeq(runID, pid)
	inv := NewID()
	mustAppend(t, s, seq.output(inv, StreamStdout, "kept\n"))

	dir, err := s.producerDir(runID, pid)
	require.NoError(t, err)
	segs, err := listSegments(dir)
	require.NoError(t, err)
	//nolint:gosec // test appends to its own temp dir
	f, err := os.OpenFile(filepath.Join(dir, segs[0].name), os.O_APPEND|os.O_WRONLY, 0)
	require.NoError(t, err)
	_, err = f.WriteString(`{"schemaVersion":1,"kind":"out`)
	require.NoError(t, err)
	require.NoError(t, f.Close())

	assert.Equal(t, "kept\n", texts(readAll(t, s, ReadRequest{RunID: runID})),
		"an uncommitted final line is not shown")

	// A fresh store instance models another process taking over the producer.
	other, err := Open(Options{Root: s.root, Now: clock.Now})
	require.NoError(t, err)
	mustAppend(t, other, seq.output(inv, StreamStdout, "after\n"))
	assert.Equal(t, "kept\nafter\n", texts(readAll(t, other, ReadRequest{RunID: runID})))
}

func TestConcurrentStoresAppendWithoutLoss(t *testing.T) {
	root := t.TempDir()
	a, err := Open(Options{Root: root})
	require.NoError(t, err)
	b, err := Open(Options{Root: root})
	require.NoError(t, err)
	runID := newRun(t, a, "u")
	inv := NewID()

	var wg sync.WaitGroup
	for _, st := range []*Store{a, b} {
		pid := newProducer(t, st, runID)
		seq := newSeq(runID, pid)
		wg.Go(func() {
			for range 40 {
				_, appendErr := st.Append([]Record{seq.output(inv, StreamStdout, "line\n")})
				assert.NoError(t, appendErr)
			}
		})
	}
	wg.Wait()

	m, err := a.Manifest(runID)
	require.NoError(t, err)
	assert.Len(t, m.Producers, 2)
	assert.Equal(t, strings.Repeat("line\n", 80), texts(readAll(t, a, ReadRequest{RunID: runID})))
}

func TestStorageRejectsSymlinks(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "u")
	pid := newProducer(t, s, runID)
	outside := t.TempDir()

	runDir, err := s.runDir(runID)
	require.NoError(t, err)
	require.NoError(t, os.RemoveAll(filepath.Join(runDir, producersDir)))
	require.NoError(t, os.Symlink(outside, filepath.Join(runDir, producersDir)))

	_, err = s.Append([]Record{newSeq(runID, pid).output(NewID(), StreamStdout, "x")})
	require.ErrorIs(t, err, ErrUnsafePath)
	entries, err := os.ReadDir(outside)
	require.NoError(t, err)
	assert.Empty(t, entries, "nothing is written through the link")
}

func TestPermissionsArePrivate(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "u")
	pid := newProducer(t, s, runID)
	mustAppend(t, s, newSeq(runID, pid).output(NewID(), StreamStdout, "x"))

	if filepath.Separator == '\\' {
		t.Skip("POSIX permission bits do not apply")
	}
	require.NoError(t, filepath.WalkDir(s.root, func(path string, d os.DirEntry, err error) error {
		require.NoError(t, err)
		info, infoErr := d.Info()
		require.NoError(t, infoErr)
		if path == s.root {
			return nil
		}
		if d.IsDir() {
			assert.Equal(t, os.FileMode(dirPerm), info.Mode().Perm(), path)
		} else {
			assert.Equal(t, os.FileMode(filePerm), info.Mode().Perm(), path)
		}

		return nil
	}))
}

func TestRunBudgetElidesOutputButKeepsSequenceAndMetadata(t *testing.T) {
	s := newSmallBudgetStore(t)
	runID := newRun(t, s, "u")
	pid := newProducer(t, s, runID)
	seq := newSeq(runID, pid)
	inv := NewID()
	chunk := strings.Repeat("y", MaxChunkBytes)

	var elided int
	for range smallRunBytes/MaxChunkBytes + 50 {
		elided += mustAppend(t, s, seq.output(inv, StreamStdout, chunk)).Elided
	}
	require.Positive(t, elided, "output past the budget is elided")

	mustAppend(t, s, seq.invocation(inv, hookCreate, InvocationFailed))
	mustAppend(t, s, seq.terminal(true))

	m, err := s.Manifest(runID)
	require.NoError(t, err)
	assert.Equal(t, CapturePartial, m.CaptureState)
	assert.Contains(t, m.Conditions, ConditionCapacity)
	assert.LessOrEqual(t, dirBytes(filepath.Join(s.root, runsDirName)), int64(smallRunBytes))

	recs := readAll(t, s, ReadRequest{RunID: runID, Hook: hookCreate, Limit: MaxReadLimit})
	var failed bool
	for i := range recs {
		failed = failed || (recs[i].Kind == KindInvocation && recs[i].State == InvocationFailed)
	}
	assert.True(t, failed, "the terminal state survives a full output budget")
}

func TestCompleteNeedsSealedTerminalAndCleanCapture(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "u")
	pid := newProducer(t, s, runID)
	seq := newSeq(runID, pid)

	resp, err := s.Read(ReadRequest{RunID: runID})
	require.NoError(t, err)
	assert.False(t, resp.Complete, "a running producer is not complete")

	mustAppend(t, s, seq.terminal(false))
	resp, err = s.Read(ReadRequest{RunID: runID})
	require.NoError(t, err)
	assert.False(t, resp.Complete, "unsealed discovery is not complete")

	require.NoError(t, s.SealDiscovery(runID))
	resp, err = s.Read(ReadRequest{RunID: runID})
	require.NoError(t, err)
	assert.True(t, resp.Complete)
	assert.Equal(t, CaptureComplete, resp.Run.CaptureState)

	require.ErrorIs(
		t,
		s.RegisterProducer(runID, ProducerRef{ProducerID: NewID()}),
		ErrDiscoverySealed,
	)
}

func TestProducerCapMarksCapturePartial(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "u")
	for range MaxProducers {
		newProducer(t, s, runID)
	}

	err := s.RegisterProducer(runID, ProducerRef{ProducerID: NewID()})

	require.ErrorIs(t, err, ErrProducerCap)
	m, err := s.Manifest(runID)
	require.NoError(t, err)
	assert.Len(t, m.Producers, MaxProducers)
	assert.Equal(t, CapturePartial, m.CaptureState)
}

func TestProducerStateNeverRegresses(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "u")
	pid := newProducer(t, s, runID)
	seq := newSeq(runID, pid)

	mustAppend(t, s, seq.terminal(false))
	mustAppend(t, s, seq.rec(Record{Kind: KindProducer, ProducerState: ProducerRunning}))

	m, err := s.Manifest(runID)
	require.NoError(t, err)
	assert.Equal(t, ProducerTerminal, m.Producers[0].State)
}

func TestOnlyParentMovesItsChild(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, "u")
	parent := newProducer(t, s, runID)
	stranger := newProducer(t, s, runID)
	childID := NewID()
	parentSeq := newSeq(runID, parent)
	strangerSeq := newSeq(runID, stranger)
	reserve := func(seq *producerSeq, state ProducerState) Record {
		return seq.rec(Record{
			Kind: KindProducer, ChildProducerID: childID, ProducerState: state,
			Location: LocationContainer,
		})
	}

	mustAppend(t, s, reserve(parentSeq, ProducerReserved))
	mustAppend(t, s, reserve(strangerSeq, ProducerUnavailable))

	m, err := s.Manifest(runID)
	require.NoError(t, err)
	child := m.Producers[m.producer(childID)]
	assert.Equal(t, parent, child.ParentProducerID)
	assert.Equal(t, ProducerReserved, child.State)

	mustAppend(t, s, reserve(parentSeq, ProducerUnavailable))
	m, err = s.Manifest(runID)
	require.NoError(t, err)
	assert.Equal(t, ProducerUnavailable, m.Producers[m.producer(childID)].State)
}

func TestAppendEnforcesStoreCapacity(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, uidA)
	pid := newProducer(t, s, runID)
	seq := newSeq(runID, pid)
	other := newRun(t, s, "other")
	f, err := os.CreateTemp(filepath.Join(s.root, runsDirName, other), "padding")
	require.NoError(t, err)
	require.NoError(t, f.Truncate(MaxStoreBytes-dirBytes(filepath.Join(s.root, runsDirName))))
	require.NoError(t, f.Close())

	res, err := s.Append([]Record{seq.output(NewID(), StreamStdout, "output")})
	require.ErrorIs(t, err, ErrCapacity)
	assert.Zero(t, res.Accepted)
	assert.Zero(t, res.Written)
	assert.LessOrEqual(t, dirBytes(filepath.Join(s.root, runsDirName)), int64(MaxStoreBytes))
}

func TestConcurrentAppendsShareStoreCapacity(t *testing.T) {
	s, _ := newTestStore(t)
	run1, run2 := newRun(t, s, uidA), newRun(t, s, "other")
	pid1, pid2 := newProducer(t, s, run1), newProducer(t, s, run2)
	otherStore, err := Open(Options{Root: s.root, Now: s.now})
	require.NoError(t, err)
	rec1 := newSeq(run1, pid1).invocation(NewID(), hookCreate, InvocationFailed)
	rec2 := newSeq(run2, pid2).invocation(NewID(), hookCreate, InvocationFailed)
	line1, err := marshalLine(rec1)
	require.NoError(t, err)
	line2, err := marshalLine(rec2)
	require.NoError(t, err)
	require.NoError(t, os.Mkdir(filepath.Join(s.root, runsDirName, "padding"), 0o700))
	f, err := os.Create(filepath.Join(s.root, runsDirName, "padding", "data"))
	require.NoError(t, err)
	remaining := int64(MaxStoreBytes) - dirBytes(filepath.Join(s.root, runsDirName))
	require.NoError(t, f.Truncate(remaining-int64(max(len(line1), len(line2)))))
	require.NoError(t, f.Close())

	start := make(chan struct{})
	errs := make(chan error, 2)
	for i, rec := range []Record{rec1, rec2} {
		store := []*Store{s, otherStore}[i]
		go func() {
			<-start
			_, appendErr := store.Append([]Record{rec})
			errs <- appendErr
		}()
	}
	close(start)
	var success, full int
	for range 2 {
		err = <-errs
		if err == nil {
			success++
		} else {
			require.ErrorIs(t, err, ErrCapacity)
			full++
		}
	}
	assert.Equal(t, 1, success)
	assert.Equal(t, 1, full)
	assert.LessOrEqual(t, dirBytes(filepath.Join(s.root, runsDirName)), int64(MaxStoreBytes))
}

func TestAppendElidesOutputNearStoreCapacity(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, uidA)
	pid := newProducer(t, s, runID)
	other := newRun(t, s, "other")
	f, err := os.CreateTemp(filepath.Join(s.root, runsDirName, other), "padding")
	require.NoError(t, err)
	require.NoError(
		t,
		f.Truncate(MaxStoreBytes-dirBytes(filepath.Join(s.root, runsDirName))-metadataReserve),
	)
	require.NoError(t, f.Close())

	rec := newSeq(runID, pid).output(NewID(), StreamStdout, "output")
	res, err := s.Append([]Record{rec})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Elided)
	assert.Equal(t, rec.Sequence, res.Accepted)
	stored := readAll(t, s, ReadRequest{RunID: runID})
	require.Len(t, stored, 1)
	assert.Empty(t, stored[0].Text)
	assert.Equal(t, len(rec.Text), stored[0].Bytes)
	m, err := s.Manifest(runID)
	require.NoError(t, err)
	assert.Contains(t, m.Conditions, ConditionCapacity)
	res, err = s.Append([]Record{rec})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Duplicates)
	assert.LessOrEqual(t, dirBytes(filepath.Join(s.root, runsDirName)), int64(MaxStoreBytes))
}

func TestAppendCountsChildManifestGrowthAtStoreLimit(t *testing.T) {
	for _, child := range []bool{true, false} {
		name := "invocation"
		if child {
			name = "child reservation"
		}
		t.Run(name, func(t *testing.T) {
			s, _ := newTestStore(t)
			runID := newRun(t, s, uidA)
			pid := newProducer(t, s, runID)
			seq := newSeq(runID, pid)
			rec := seq.invocation(NewID(), hookCreate, InvocationFailed)
			if child {
				seq = newSeq(runID, pid)
				rec = seq.rec(Record{
					Kind: KindProducer, ChildProducerID: NewID(), ProducerState: ProducerReserved,
					Location: LocationContainer,
				})
			}
			line, err := marshalLine(rec)
			require.NoError(t, err)
			runsDir := filepath.Join(s.root, runsDirName)
			require.NoError(t, os.Mkdir(filepath.Join(runsDir, "padding"), 0o700))
			f, err := os.CreateTemp(filepath.Join(runsDir, "padding"), "data")
			require.NoError(t, err)
			require.NoError(t, f.Truncate(MaxStoreBytes-dirBytes(runsDir)-int64(len(line))))
			require.NoError(t, f.Close())

			res, err := s.Append([]Record{rec})
			if child {
				require.ErrorIs(t, err, ErrCapacity)
				assert.Zero(t, res.Written)
			} else {
				require.NoError(t, err)
				assert.Equal(t, 1, res.Written)
				assert.Equal(t, int64(MaxStoreBytes), dirBytes(runsDir))
			}
			assert.LessOrEqual(t, dirBytes(runsDir), int64(MaxStoreBytes))
		})
	}
}

func TestAppendCountsManifestGrowthAtRunLimit(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, uidA)
	pid := newProducer(t, s, runID)
	rec := newSeq(runID, pid).rec(Record{
		Kind: KindProducer, ChildProducerID: NewID(), ProducerState: ProducerReserved,
		Location: LocationContainer,
	})
	line, err := marshalLine(rec)
	require.NoError(t, err)
	runDir, err := s.runDir(runID)
	require.NoError(t, err)
	s.maxRunBytes = dirBytes(runDir) + int64(len(line))

	_, err = s.Append([]Record{rec})
	require.ErrorIs(t, err, ErrCapacity)
	assert.LessOrEqual(t, dirBytes(runDir), s.maxRunBytes)
}

func TestAppendReclaimsCompletedBeforeEliding(t *testing.T) {
	s, _ := newTestStore(t)
	old := newRun(t, s, "old")
	finishRun(t, s, old)
	runID := newRun(t, s, uidA)
	pid := newProducer(t, s, runID)
	require.NoError(t, s.withStoreLock(false, func() error {
		n := int64(MaxStoreBytes) - s.usage.Total - metadataReserve
		pad := filepath.Join(s.root, runsDirName, old, "padding")
		f, err := os.Create(pad) //nolint:gosec // test path under t.TempDir
		if err != nil {
			return err
		}
		err = f.Truncate(n)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		s.usage.add(old, n)
		return nil
	}))
	rec := newSeq(runID, pid).output(NewID(), StreamStdout, "keep this output")
	res, err := s.Append([]Record{rec})
	require.NoError(t, err)
	require.Zero(t, res.Elided)
	require.Equal(t, rec.Text, texts(readAll(t, s, ReadRequest{RunID: runID})))
	_, err = s.Manifest(old)
	require.ErrorIs(t, err, ErrNotFound)
}

func TestUsageTracksManifestAndPruneAcrossStores(t *testing.T) {
	s, clock := newTestStore(t)
	runID := newRun(t, s, uidA)
	finishRun(t, s, runID)
	other, err := Open(Options{Root: s.root, Now: s.now})
	require.NoError(t, err)
	require.NoError(t, other.AddCondition(runID, ConditionCapacity))
	require.NoError(t, s.withStoreLock(false, func() error {
		assert.Equal(t, dirBytes(filepath.Join(s.root, runsDirName)), s.usage.Total)
		assert.Equal(t, dirBytes(filepath.Join(s.root, runsDirName, runID)), s.usage.Runs[runID])
		return nil
	}))
	clock.Advance(RetentionAge + time.Hour)
	require.NoError(t, other.Prune())
	require.NoError(t, s.withStoreLock(false, func() error {
		assert.Equal(t, dirBytes(filepath.Join(s.root, runsDirName)), s.usage.Total)
		assert.NotContains(t, s.usage.Runs, runID)
		return nil
	}))
}

func TestAppendKeepsRecordWhenManifestWriteFails(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, uidA)
	pid := newProducer(t, s, runID)
	seq := newSeq(runID, pid)
	rec := seq.terminal(true)
	next := seq.output(NewID(), StreamStdout, "after")

	s.manifestFault = func() error { return errors.New("manifest disk error") }
	res, err := s.Append([]Record{rec})
	require.Error(t, err)
	assert.Equal(t, rec.Sequence, res.Accepted, "a committed line is acknowledged")
	assert.Equal(t, 1, res.Written)
	stored := readAll(t, s, ReadRequest{RunID: runID})
	require.Len(t, stored, 1, "a line a peer may have read is never rolled back")
	assert.Equal(t, rec.Sequence, stored[0].Sequence)
	m, err := s.Manifest(runID)
	require.NoError(t, err)
	assert.Equal(t, ProducerRunning, m.Producers[0].State, "the manifest is behind until healed")

	s.manifestFault = nil
	res, err = s.Append([]Record{rec})
	require.NoError(t, err)
	assert.Equal(t, rec.Sequence, res.Accepted)
	assert.Equal(t, 1, res.Duplicates, "the same sequence is a duplicate on retry")
	assert.Zero(t, res.Written)

	res, err = s.Append([]Record{next})
	require.NoError(t, err)
	assert.Equal(t, next.Sequence, res.Accepted)
	assert.Equal(t, 1, res.Written)
	stored = readAll(t, s, ReadRequest{RunID: runID})
	require.Len(t, stored, 2, "no record is lost or repeated")
	m, err = s.Manifest(runID)
	require.NoError(t, err)
	assert.Equal(t, ProducerTerminal, m.Producers[0].State, "the next append repairs the manifest")
	assert.False(t, m.Active())
	runsDir := filepath.Join(s.root, runsDirName)
	require.NoError(t, s.withStoreLock(false, func() error {
		assert.Equal(t, dirBytes(runsDir), s.usage.Total)
		return nil
	}))
}

func TestRecorderCloseLandsAfterManifestWriteFailure(t *testing.T) {
	s, _ := newTestStore(t)
	runID := newRun(t, s, uidA)
	rec, err := NewRecorder(RecorderOptions{Backend: s, RunID: runID, Location: LocationHost})
	require.NoError(t, err)
	rec.Invocation(Invocation{ID: NewID(), Hook: hookCreate, State: InvocationRunning})

	s.manifestFault = func() error { return errors.New("manifest disk error") }
	rec.Close(ProducerTerminal, true)
	require.Error(t, rec.Err())
	s.manifestFault = nil
	rec.Close(ProducerTerminal, true)

	m, err := s.Manifest(runID)
	require.NoError(t, err)
	assert.Equal(t, ProducerTerminal, m.Producers[0].State)
	assert.False(t, m.Active())
	recs := readAll(t, s, ReadRequest{RunID: runID})
	require.Len(t, recs, 4)
	assert.Equal(t, uint64(4), recs[3].Sequence)
	assert.Equal(t, KindProducer, recs[3].Kind)
}

func TestManifestRecoversAfterRestart(t *testing.T) {
	for _, retry := range []bool{true, false} {
		name := "next record"
		if retry {
			name = "duplicate retry"
		}
		t.Run(name, func(t *testing.T) {
			s, _ := newTestStore(t)
			runID := newRun(t, s, uidA)
			pid := newProducer(t, s, runID)
			seq := newSeq(runID, pid)
			rec := seq.terminal(true)
			next := seq.output(NewID(), StreamStdout, "after")
			later := seq.output(NewID(), StreamStdout, "later")

			s.manifestFault = func() error { return errors.New("manifest disk error") }
			_, err := s.Append([]Record{rec})
			require.Error(t, err)

			reopened, err := Open(Options{Root: s.root, Now: s.now})
			require.NoError(t, err)
			batch, rest := []Record{next}, []Record{later}
			if retry {
				batch, rest = []Record{rec}, []Record{next, later}
			}
			mustAppend(t, reopened, batch...)

			m, err := reopened.Manifest(runID)
			require.NoError(t, err)
			assert.Equal(t, ProducerTerminal, m.Producers[0].State)
			assert.Equal(t, rec.Sequence, m.Producers[0].AppliedSeq)
			assert.False(t, m.Active())

			again, err := Open(Options{Root: s.root, Now: s.now})
			require.NoError(t, err)
			mustAppend(t, again, rest...)
			assert.Len(
				t,
				readAll(t, again, ReadRequest{RunID: runID}),
				3,
				"no record is lost or repeated",
			)
			after, err := again.Manifest(runID)
			require.NoError(t, err)
			assert.Equal(
				t,
				m.UpdatedAt,
				after.UpdatedAt,
				"a manifest already in sync is not rewritten",
			)
		})
	}
}

// padStore fills the store to MaxStoreBytes with a file under run.
func padStore(t *testing.T, s *Store, run string) {
	t.Helper()
	require.NoError(t, s.withStoreLock(true, func() error {
		require.NoError(t, os.MkdirAll(filepath.Join(s.root, runsDirName, run), 0o700))
		n := int64(MaxStoreBytes) - s.usage.Total
		f, err := os.Create( //nolint:gosec // test path under t.TempDir
			filepath.Join(s.root, runsDirName, run, "padding"),
		)
		require.NoError(t, err)
		require.NoError(t, f.Truncate(n))
		require.NoError(t, f.Close())
		s.usage.add(run, n)

		return nil
	}))
}

// staleManifestStore commits a terminal record whose manifest write failed.
func staleManifestStore(t *testing.T) (*Store, string, Record) {
	t.Helper()
	s, _ := newTestStore(t)
	runID := newRun(t, s, uidA)
	pid := newProducer(t, s, runID)
	rec := newSeq(runID, pid).terminal(true)
	s.manifestFault = func() error { return errors.New("manifest disk error") }
	_, err := s.Append([]Record{rec})
	require.Error(t, err)

	return s, runID, rec
}

func TestRecoveryStaysWithinStoreLimit(t *testing.T) {
	t.Run("nothing to reclaim", func(t *testing.T) {
		first, runID, rec := staleManifestStore(t)
		second, err := Open(Options{Root: first.root, Now: first.now})
		require.NoError(t, err)
		padStore(t, second, "padding")

		_, err = second.Append([]Record{rec})
		require.ErrorIs(t, err, ErrCapacity)
		assert.LessOrEqual(
			t,
			dirBytes(filepath.Join(first.root, runsDirName)),
			int64(MaxStoreBytes),
		)
		m, err := second.Manifest(runID)
		require.NoError(t, err)
		assert.Equal(
			t,
			ProducerRunning,
			m.Producers[0].State,
			"the manifest is not grown past the limit",
		)
	})

	t.Run("reclaims a completed run", func(t *testing.T) {
		first, runID, rec := staleManifestStore(t)
		second, err := Open(Options{Root: first.root, Now: first.now})
		require.NoError(t, err)
		old := newRun(t, second, "old")
		finishRun(t, second, old)
		padStore(t, second, old)

		res, err := second.Append([]Record{rec})
		require.NoError(t, err)
		assert.Equal(t, 1, res.Duplicates)
		assert.LessOrEqual(
			t,
			dirBytes(filepath.Join(first.root, runsDirName)),
			int64(MaxStoreBytes),
		)
		m, err := second.Manifest(runID)
		require.NoError(t, err)
		assert.Equal(t, ProducerTerminal, m.Producers[0].State)
		_, err = second.Manifest(old)
		require.ErrorIs(t, err, ErrNotFound)
	})
}

func TestAppendKeepsOldRunsWhenRunBudgetBlocksOutput(t *testing.T) {
	s, _ := newTestStore(t)
	old := newRun(t, s, "old")
	finishRun(t, s, old)
	runID := newRun(t, s, uidA)
	pid := newProducer(t, s, runID)
	require.NoError(t, s.withStoreLock(false, func() error {
		// Room for the elided line but not for a full output plus the reserve.
		headroom := int64(finalStateReserve + metadataReserve/2)
		n := int64(MaxStoreBytes) - s.usage.Total - headroom
		f, err := os.Create( //nolint:gosec // test path
			filepath.Join(s.root, runsDirName, old, "padding"),
		)
		if err != nil {
			return err
		}
		err = f.Truncate(n)
		closeErr := f.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
		s.usage.add(old, n)
		s.maxRunBytes = s.usage.Runs[runID] + metadataReserve

		return nil
	}))

	rec := newSeq(runID, pid).output(NewID(), StreamStdout, "dropped output")
	res, err := s.Append([]Record{rec})
	require.NoError(t, err)
	assert.Equal(t, 1, res.Elided)
	_, err = s.Manifest(old)
	require.NoError(t, err, "an old run is not reclaimed for output the run budget drops")
}
