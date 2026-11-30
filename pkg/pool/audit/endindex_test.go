//go:build !windows

package audit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy-signals/envelope"
	"github.com/stretchr/testify/suite"
)

const (
	endSession   = "p-test-pool-aaaaaaaaaa"
	endSessionB  = "p-test-pool-bbbbbbbbbb"
	endFirstID   = "01ARZ3NDEKTSV4RRFFQ69G5FA1"
	endSecondID  = "01ARZ3NDEKTSV4RRFFQ69G5FA2"
	endSecretID  = "01SECRETIDQQQQQQQQQQQQQQQQ"
	endSecretSes = "p-secret-session-zzzz"
	endPool      = "test-pool"
	endHost      = "test-host"
)

type EndIndexSuite struct {
	suite.Suite
	dir   string
	clock time.Time
}

func TestEndIndexSuite(t *testing.T) {
	suite.Run(t, new(EndIndexSuite))
}

func (s *EndIndexSuite) SetupTest() {
	s.dir = filepath.Join(s.T().TempDir(), "audit")
	s.clock = time.Date(2026, 11, 22, 10, 0, 0, 0, time.UTC)
}

func endRecord(id, session string) []byte {
	return []byte(`{"id":"` + id + `","type":"session.end","session":"` + session + `"}`)
}

func end(st *Store, id, session string) error {
	return st.AppendUniqueEnd(endRecord(id, session), id, session, "")
}

func (s *EndIndexSuite) TestDuplicateEndIsRefused() {
	st := s.open()
	s.Require().NoError(end(st, endFirstID, endSession))
	s.Require().NoError(end(st, endFirstID, endSession))
	s.Require().NoError(end(st, endFirstID, endSessionB))
	s.Require().NoError(end(st, endSecondID, endSession))
	s.Require().NoError(end(st, endSecondID, endSession))
	s.Equal(1, s.countIn(dayOne, endSecondID))
	s.Equal(2, s.countIn(dayOne, endFirstID))
}

func (s *EndIndexSuite) TestTwoStoresEndingTheSameSessionAtOnceWriteOneRecord() {
	stores := []*Store{s.open(), s.open()}
	for round := range 10 {
		id := fmt.Sprintf("round-%02d", round)
		errs := make(chan error, 8)
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				errs <- end(stores[i%2], id, endSession)
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			s.Require().NoError(err)
		}
		s.Equal(1, s.countIn(dayOne, id), id)
	}
}

func (s *EndIndexSuite) TestAnotherStoresAppendIsReadFromTheTailOnly() {
	a := s.open()
	filler := []byte(`{"filler":"` + strings.Repeat("x", 1000) + `"}`)
	for range 300 {
		s.Require().NoError(a.Append(filler))
	}
	s.Require().NoError(end(a, endFirstID, endSession))
	before := a.EndIndexStats()

	s.Require().NoError(end(s.open(), endSecondID, endSession))
	s.Require().NoError(end(a, endSecondID, endSession))

	after := a.EndIndexStats()
	s.Equal(1, s.countIn(dayOne, endSecondID))
	s.Equal(before.Rebuilds, after.Rebuilds)
	info, err := os.Stat(s.dayPath(dayOne))
	s.Require().NoError(err)
	s.Positive(after.LastScannedBytes)
	s.Less(after.LastScannedBytes, info.Size()/10)
}

func (s *EndIndexSuite) TestTruncatedDayIsRebuilt() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	s.Require().NoError(end(a, endSecondID, endSession))
	before := a.EndIndexStats()
	s.Require().NoError(os.Truncate(s.dayPath(dayOne), 0))

	s.Require().NoError(end(a, endFirstID, endSession))

	s.Equal(1, s.countIn(dayOne, endFirstID))
	s.Equal(0, s.countIn(dayOne, endSecondID))
	s.Greater(a.EndIndexStats().Rebuilds, before.Rebuilds)
}

func (s *EndIndexSuite) TestRewrittenDayIsRebuilt() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	pad := []byte(`{"pad":"` + strings.Repeat("p", 300) + `"}`)
	s.writeDay(dayOne, endRecord(endSecondID, endSession), pad)

	s.Require().NoError(end(a, endFirstID, endSession))
	s.Require().NoError(end(a, endSecondID, endSession))

	s.Equal(1, s.countIn(dayOne, endFirstID))
	s.Equal(1, s.countIn(dayOne, endSecondID))
}

func (s *EndIndexSuite) TestReplacedDayFileIsRebuilt() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	pad := []byte(`{"pad":"` + strings.Repeat("p", 300) + `"}`)
	other := filepath.Join(s.dir, "replacement")
	var buf bytes.Buffer
	buf.Write(endRecord(endSecondID, endSession))
	buf.WriteByte('\n')
	buf.Write(pad)
	buf.WriteByte('\n')
	s.Require().NoError(os.WriteFile(other, buf.Bytes(), fileMode))
	s.Require().NoError(os.Rename(other, s.dayPath(dayOne)))

	s.Require().NoError(end(a, endFirstID, endSession))
	s.Require().NoError(end(a, endSecondID, endSession))

	s.Equal(1, s.countIn(dayOne, endFirstID))
	s.Equal(1, s.countIn(dayOne, endSecondID))
}

func (s *EndIndexSuite) TestReplacedFileWithTheSameTailIsRebuilt() {
	a := s.open()
	pad := []byte(`{"pad":"` + strings.Repeat("p", 5000) + `"}`)
	s.Require().NoError(end(a, endFirstID, endSession))
	s.Require().NoError(a.Append(pad))
	s.Require().NoError(end(a, endSecondID, endSession))
	const otherID = "01ARZ3NDEKTSV4RRFFQ69G5FA9"
	s.Require().Len(otherID, len(endFirstID))
	other := filepath.Join(s.dir, "replacement")
	var buf bytes.Buffer
	for _, l := range [][]byte{endRecord(otherID, endSession), pad, endRecord(endSecondID, endSession)} {
		buf.Write(l)
		buf.WriteByte('\n')
	}
	s.Require().NoError(os.WriteFile(other, buf.Bytes(), fileMode))
	s.Require().NoError(os.Rename(other, s.dayPath(dayOne)))

	s.Require().NoError(end(a, endFirstID, endSession))

	s.Equal(1, s.countIn(dayOne, endFirstID))
}

func (s *EndIndexSuite) TestTornTailIsIgnoredAndRepaired() {
	torn := `{"id":"` + endSecondID + `","type":"session.end","sess`
	s.Require().NoError(os.MkdirAll(s.dir, dirMode))
	data := string(endRecord(endFirstID, endSession)) + "\n" + torn
	s.Require().NoError(os.WriteFile(s.dayPath(dayOne), []byte(data), fileMode))
	a := s.open()

	s.Require().NoError(end(a, endSecondID, endSession))
	s.Require().NoError(end(a, endSecondID, endSession))
	s.Require().NoError(end(a, endFirstID, endSession))

	s.Equal(1, s.countIn(dayOne, endFirstID))
	s.Equal(1, s.countIn(dayOne, endSecondID))
	got, err := os.ReadFile(s.dayPath(dayOne))
	s.Require().NoError(err)
	s.NotContains(string(got), "sess\n")
	s.Len(strings.Split(strings.TrimSuffix(string(got), "\n"), "\n"), 2)
}

func (s *EndIndexSuite) TestDayRolloverKeepsTheDedupe() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	s.clock = s.clock.Add(24 * time.Hour)

	s.Require().
		NoError(a.AppendUniqueEnd(endRecord(endFirstID, endSession), endFirstID, endSession, dayOne))
	s.Require().
		NoError(a.AppendUniqueEnd(endRecord(endSecondID, endSession), endSecondID, endSession, dayOne))
	s.Require().
		NoError(a.AppendUniqueEnd(endRecord(endSecondID, endSession), endSecondID, endSession, dayOne))

	s.Equal(1, s.countIn(dayOne, endFirstID))
	s.Equal(0, s.countIn(dayTwo, endFirstID))
	s.Equal(1, s.countIn(dayTwo, endSecondID))
}

func (s *EndIndexSuite) TestIndexIsBoundedAndFallsBackToTheFullScan() {
	a := s.open()
	a.ended.maxKeys = 3
	ids := []string{"id-0", "id-1", "id-2", "id-3", "id-4", "id-5"}
	for _, id := range ids {
		s.Require().NoError(end(a, id, endSession))
	}
	s.True(a.ended.disabled)
	s.Positive(a.EndIndexStats().Fallbacks)
	for _, id := range ids {
		s.Require().NoError(end(a, id, endSession))
		s.Equal(1, s.countIn(dayOne, id), id)
	}
}

func (s *EndIndexSuite) TestTooManyDaysTakeTheFullScan() {
	for _, day := range []string{"2026-11-18", "2026-11-19", "2026-11-20", "2026-11-21", dayOne} {
		s.writeDay(day, []byte(`{"other":1}`))
	}
	s.writeDay("2026-11-18", endRecord(endFirstID, endSession))
	a := s.open()

	s.Require().NoError(end(a, endFirstID, endSession))

	s.Equal(0, s.countIn(dayOne, endFirstID))
	s.Equal(uint64(1), a.EndIndexStats().Fallbacks)
}

func (s *EndIndexSuite) TestSymlinkedDayFileIsRefused() {
	s.Require().NoError(os.MkdirAll(s.dir, dirMode))
	target := filepath.Join(s.T().TempDir(), "elsewhere")
	s.Require().NoError(os.WriteFile(target, nil, fileMode))
	s.Require().NoError(os.Symlink(target, s.dayPath(dayOne)))

	s.Require().Error(end(s.open(), endFirstID, endSession))

	data, err := fs.ReadFile(os.DirFS(filepath.Dir(target)), filepath.Base(target))
	s.Require().NoError(err)
	s.Empty(data)
}

func (s *EndIndexSuite) TestEndKeyIsTheFullScanIdentity() {
	records := []string{
		string(endRecord(endFirstID, endSession)),
		`{"type":"session.end","session":"` + endSession + `","id":"` + endFirstID + `"}`,
		`{"id": "` + endFirstID + `", "type": "session.end", "session": "` + endSession + `"}`,
		string(endRecord(endFirstID, endSessionB)),
		`{"id":"` + endFirstID + `","type":"session.end"}`,
		`{"id":"` + endFirstID + `","type":"session.end","session":""}`,
		`{"id":"` + endFirstID + `","type":"session.end","session":null}`,
		`{"id":"` + endFirstID + `","type":"session.end","session":7}`,
		`{"id":7,"type":"session.end","session":"` + endSession + `"}`,
		`{"id":"` + endFirstID + `","type":"session.request","session":"` + endSession + `"}`,
		`{"id":"` + endFirstID + `","type":"x","data":{"k":"session.end"},"session":"` + endSession + `"}`,
		`{"id":"` + endFirstID + `X","type":"session.end","session":"` + endSession + `"}`,
		`not json session.end ` + endFirstID,
		`{"id":"` + endFirstID + `","type":"session\u002eend","session":"` + endSession + `"}`,
		`{"id":"01ARZ3NDEKTSV4RRFFQ69G5FA\u0031","type":"session.end","session":"` + endSession + `"}`,
		`{"id":"` + endFirstID + `","type":"session.end","session":"p-test-pool-\u0061aaaaaaaaa"}`,
	}
	for _, session := range []string{endSession, ""} {
		e := Event{ID: endFirstID, Type: envelope.AuditSessionEnd, Session: session}
		want := keyOfEnd(e.ID, e.Session)
		legacy := endMatch(e.ID, e.Session)
		for _, rec := range records {
			got, ok := endKeyOf([]byte(rec))
			s.Equal(legacy([]byte(rec)), ok && got == want, "session %q record %s", session, rec)
		}
	}
}

func (s *EndIndexSuite) TestEscapedRecordsAreHandledLikeTheFullScan() {
	escapedType := `{"id":"` + endFirstID + `","type":"session\u002eend","session":"` + endSession + `"}`
	escapedID := `{"id":"01ARZ3NDEKTSV4RRFFQ69G5FA\u0032","type":"session.end","session":"` + endSession + `"}`
	for _, indexed := range []bool{true, false} {
		s.writeDay(dayOne, []byte(escapedType), []byte(escapedID))
		a := s.open()
		if !indexed {
			a.ended.disabled, a.ended.days = true, nil
		}

		s.Require().NoError(end(a, endFirstID, endSession))
		s.Equal(1, s.countIn(dayOne, endFirstID), "escaped type, indexed %v", indexed)

		s.Require().NoError(end(a, endSecondID, endSession))
		s.Require().NoError(end(a, endSecondID, endSession))
		s.Equal(1, s.countIn(dayOne, endSecondID), "escaped id, indexed %v", indexed)
	}
}

func (s *EndIndexSuite) TestSameSizeRewriteInPlaceIsRebuilt() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	s.Require().NoError(a.Append([]byte(`{"pad":"` + strings.Repeat("p", 5000) + `"}`)))
	s.Require().NoError(end(a, endSecondID, endSession))
	const otherID = "01ARZ3NDEKTSV4RRFFQ69G5FA9"
	s.Require().Len(otherID, len(endFirstID))
	root, err := os.OpenRoot(s.dir)
	s.Require().NoError(err)
	defer func() { _ = root.Close() }()
	name := dayOne + fileExt
	data, err := root.ReadFile(name)
	s.Require().NoError(err)
	s.Require().
		NoError(root.WriteFile(name, bytes.Replace(data, []byte(endFirstID), []byte(otherID), 1), fileMode))
	later := time.Now().Add(time.Hour)
	s.Require().NoError(root.Chtimes(name, later, later))

	s.Require().NoError(end(a, endFirstID, endSession))

	s.Equal(1, s.countIn(dayOne, endFirstID))
}

func (s *EndIndexSuite) TestFileOthersCanWriteIsNeverIndexed() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	root := s.openRoot()
	s.Require().NoError(root.Chmod(dayOne+fileExt, 0o660))

	s.Require().NoError(end(a, endFirstID, endSession))
	b := s.open()
	s.Require().NoError(end(b, endFirstID, endSession))

	s.Equal(1, s.countIn(dayOne, endFirstID))
	s.Zero(a.EndIndexStats().Keys)
	s.Zero(b.EndIndexStats().Keys)
}

func (s *EndIndexSuite) TestModificationTimeMovingBackwardsRebuildsTheDay() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	before := a.EndIndexStats().Rebuilds
	f, err := os.OpenFile(s.dayPath(dayOne), os.O_APPEND|os.O_WRONLY, fileMode)
	s.Require().NoError(err)
	_, err = f.Write(append(endRecord(endSecondID, endSession), '\n'))
	s.Require().NoError(err)
	s.Require().NoError(f.Close())
	past := time.Now().Add(-time.Hour)
	s.Require().NoError(os.Chtimes(s.dayPath(dayOne), past, past))

	s.Require().NoError(end(a, endSecondID, endSession))

	s.Equal(1, s.countIn(dayOne, endSecondID))
	s.Greater(a.EndIndexStats().Rebuilds, before)
}

// An in-place rewrite that keeps the tail and the modification time is not
// noticed by a running store. A new store rebuilds from the file at open.
func (s *EndIndexSuite) TestRestartRebuildsWhatARunningStoreCannotSee() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	s.Require().NoError(a.Append([]byte(`{"pad":"` + strings.Repeat("p", 5000) + `"}`)))
	s.Require().NoError(end(a, endSecondID, endSession))
	const otherID = "01ARZ3NDEKTSV4RRFFQ69G5FA9"
	s.Require().Len(otherID, len(endFirstID))
	info, err := os.Stat(s.dayPath(dayOne))
	s.Require().NoError(err)
	data, err := os.ReadFile(s.dayPath(dayOne))
	s.Require().NoError(err)
	rewritten := bytes.Replace(data, []byte(endFirstID), []byte(otherID), 1)
	root := s.openRoot()
	s.Require().NoError(root.WriteFile(dayOne+fileExt, rewritten, fileMode))
	s.Require().NoError(root.Chtimes(dayOne+fileExt, info.ModTime(), info.ModTime()))

	s.Require().NoError(end(a, endFirstID, endSession))
	s.Zero(s.countIn(dayOne, endFirstID))

	b := s.open()
	s.Require().NoError(end(b, endFirstID, endSession))
	s.Equal(1, s.countIn(dayOne, endFirstID))
}

func (s *EndIndexSuite) TestEscapedIdAppendIsCountedLikeARestartedStore() {
	const id = "id-" + endFirstID
	escaped := []byte(
		`{"id":"i\u0064-` + endFirstID + `","type":"session.end","session":"` + endSession + `"}`,
	)
	for _, restart := range []bool{false, true} {
		s.dir = filepath.Join(s.T().TempDir(), "audit")
		a := s.open()
		s.Require().NoError(a.AppendUniqueEnd(escaped, id, endSession, ""))
		next := a
		if restart {
			next = s.open()
		}

		s.Require().NoError(end(next, id, endSession))

		s.Equal(1, s.countIn(dayOne, id), "restart %v", restart)
	}
}

func (s *EndIndexSuite) TestRebuildBudgetLeavesOutTheStaleDay() {
	a := s.open()
	a.ended.maxKeys = 2
	s.Require().NoError(end(a, endFirstID, endSession))
	s.Require().NoError(end(a, endSecondID, endSession))
	pad := []byte(`{"pad":"` + strings.Repeat("p", 300) + `"}`)
	s.writeDay(dayOne, endRecord(endFirstID, endSession), pad)
	snap, err := a.openSnapshotUnlocked(dayOne)
	s.Require().NoError(err)
	defer func() { _ = snap.f.Close() }()
	a.ended.mu.Lock()
	defer a.ended.mu.Unlock()

	day, rebuilt := a.ended.dayFor(dayOne, snap)

	s.True(rebuilt)
	s.Empty(day.keys)
	s.Nil(a.ended.days[dayOne])
	s.Equal(2, a.ended.budget(a.ended.days[dayOne]))
}

func (s *EndIndexSuite) TestLogsAreWrittenAfterTheDirectoryLockIsReleased() {
	var free, blocked atomic.Int32
	handler := statsReadingHandler{read: func() {
		lock, err := newFlock(filepath.Join(s.dir, lockName))
		if err != nil {
			blocked.Add(1)
			return
		}
		defer func() { _ = lock.Close() }()
		if acquire(lock, 200*time.Millisecond, false) != nil {
			blocked.Add(1)
			return
		}
		free.Add(1)
	}}
	s.writeDay(dayOne, endRecord(endFirstID, endSession))
	st := s.open(WithLogger(slog.New(handler)))
	s.Require().NoError(end(s.open(), endSecondID, endSession))

	s.Require().NoError(end(st, endSecondID+"X", endSession))

	s.GreaterOrEqual(free.Load(), int32(2))
	s.Zero(blocked.Load())
}

func (s *EndIndexSuite) TestAnOperationWritesOnlyItsOwnLogs() {
	a := s.open()
	x := &a.ended
	var got []string
	queue := func(name string) {
		x.mu.Lock()
		defer x.mu.Unlock()
		x.logLater(func(*slog.Logger) { got = append(got, name) })
	}
	queue("first")
	mine := x.takeLogs()
	queue("second")

	x.emitLogs(mine)

	s.Equal([]string{"first"}, got)
	x.emitLogs(x.takeLogs())
	s.Equal([]string{"first", "second"}, got)
}

func (s *EndIndexSuite) TestKeyCapReachedWhileCatchingUpDropsTheIndex() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	b := s.open()
	for i := range 5 {
		s.Require().NoError(end(b, fmt.Sprintf("other-%d", i), endSession))
	}
	a.ended.maxKeys = 3

	s.Require().NoError(end(a, endSecondID, endSession))

	s.True(a.ended.disabled)
	s.Empty(a.ended.days)
	s.Equal(1, s.countIn(dayOne, endSecondID))
}

func (s *EndIndexSuite) TestLocalAppendsNeverHoldMoreKeysThanTheCap() {
	a := s.open()
	a.ended.maxKeys = 1
	s.Require().NoError(end(a, endFirstID, endSession))
	s.LessOrEqual(a.ended.total(), 1)

	s.Require().NoError(end(a, endSecondID, endSession))

	s.True(a.ended.disabled)
	s.LessOrEqual(a.ended.total(), 1)
	s.Zero(a.EndIndexStats().Keys)
	s.Require().NoError(end(a, endSecondID, endSession))
	s.Equal(1, s.countIn(dayOne, endSecondID))
}

func (s *EndIndexSuite) TestLogHandlerMayReadTheStats() {
	var st *Store
	handler := statsReadingHandler{read: func() { _ = st.EndIndexStats() }}
	st = s.open(WithLogger(slog.New(handler)))
	st.ended.maxKeys = 1
	done := make(chan error, 1)
	go func() {
		if err := end(st, endFirstID, endSession); err != nil {
			done <- err
			return
		}
		done <- end(st, endSecondID, endSession)
	}()

	select {
	case err := <-done:
		s.Require().NoError(err)
	case <-time.After(10 * time.Second):
		s.FailNow("end deadlocked on a log handler that reads the stats")
	}
	s.True(st.ended.disabled)
}

type statsReadingHandler struct{ read func() }

func (h statsReadingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h statsReadingHandler) Handle(context.Context, slog.Record) error {
	h.read()
	return nil
}

func (h statsReadingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h statsReadingHandler) WithGroup(string) slog.Handler { return h }

func (s *EndIndexSuite) TestConsumeStopsAtTheKeyBudget() {
	var lines [][]byte
	for i := range 6 {
		lines = append(lines, endRecord(fmt.Sprintf("id-%d", i), endSession))
	}
	s.writeDay(dayOne, lines...)
	st := s.open()
	snap, err := st.openSnapshotUnlocked(dayOne)
	s.Require().NoError(err)
	defer func() { _ = snap.f.Close() }()
	day := &dayIndex{keys: make(map[endKey]struct{})}

	err = day.consume(snap, 3)

	s.Require().ErrorIs(err, errKeyCap)
	s.Len(day.keys, 3)
}

func (s *EndIndexSuite) TestFailedCatchUpKeepsNoPartialDay() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	b := s.open()
	s.Require().NoError(end(b, endSecondID, endSession))
	f, err := os.OpenFile(s.dayPath(dayOne), os.O_APPEND|os.O_WRONLY, fileMode)
	s.Require().NoError(err)
	_, err = f.WriteString(strings.Repeat("x", MaxLineBytes+10) + "\n")
	s.Require().NoError(err)
	s.Require().NoError(f.Close())

	s.Require().Error(end(a, "third-id", endSession))

	s.Empty(a.ended.days)
}

func (s *EndIndexSuite) TestAppendOnAnotherFileDropsTheDay() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	day := a.ended.days[dayOne]
	s.Require().NotNil(day)
	other := filepath.Join(s.T().TempDir(), "other")
	s.Require().NoError(os.WriteFile(other, []byte("x"), fileMode))
	info, err := os.Stat(other)
	s.Require().NoError(err)

	a.ended.noteAppend(
		dayOne,
		keyOfEnd("n", "s"),
		writeMark{info: info, start: day.off, end: day.off + 1},
	)

	s.NotContains(a.ended.days, dayOne)
}

func (s *EndIndexSuite) TestOpenBuildsTheIndexFromTheLastTwoDays() {
	a := s.open()
	s.Require().NoError(end(a, endFirstID, endSession))
	s.Require().NoError(end(a, endSecondID, endSession))

	b := s.open()
	warm := b.EndIndexStats()
	s.Equal(uint64(1), warm.Rebuilds)
	s.Equal(2, warm.Keys)
	s.Positive(warm.LastRebuild)

	s.Require().NoError(end(b, endFirstID, endSession))
	after := b.EndIndexStats()
	s.Equal(1, s.countIn(dayOne, endFirstID))
	s.Equal(warm.Rebuilds, after.Rebuilds)
	s.Zero(after.LastScannedBytes)
}

func (s *EndIndexSuite) TestTimingLinesCarryNoIdentifiers() {
	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelDebug}))
	a := s.open()
	s.Require().NoError(end(a, endSecretID, endSecretSes))
	b := s.open(WithLogger(logger))
	s.Require().NoError(end(a, "third-id", "third-session"))
	s.Require().NoError(end(b, endSecretID, endSecretSes))

	text := out.String()
	s.Contains(text, "audit end index rebuilt")
	s.Contains(text, "audit end index caught up")
	for _, secret := range []string{endSecretID, endSecretSes, "third", s.dir, fileExt} {
		s.NotContains(text, secret)
	}
}

func (s *EndIndexSuite) TestWritersOnTwoStoresEndOneSessionAtOnce() {
	cfg := WriterConfig{
		Pool:          endPool,
		Host:          endHost,
		PolicyVersion: writerTestVersion,
		ConfigVersion: writerTestVersion,
		Now:           func() time.Time { return s.clock },
	}
	var writers []*Writer
	for range 2 {
		w, err := NewWriter(s.open(), cfg)
		s.Require().NoError(err)
		writers = append(writers, w)
	}
	for range 6 {
		event := writerTestEvent(envelope.AuditSessionEnd)
		event.ID = envelope.NewID()
		errs := make(chan error, 6)
		var wg sync.WaitGroup
		for i := range 6 {
			wg.Go(func() {
				errs <- writers[i%2].Write(event)
			})
		}
		wg.Wait()
		close(errs)
		for err := range errs {
			s.Require().NoError(err)
		}
		s.Equal(1, s.countIn(dayOne, event.ID), event.ID)
	}
}

func (s *EndIndexSuite) open(opts ...Option) *Store {
	clock := WithClock(func() time.Time { return s.clock })
	st, err := Open(s.dir, append([]Option{clock}, opts...)...)
	s.Require().NoError(err)
	return st
}

func (s *EndIndexSuite) openRoot() *os.Root {
	root, err := os.OpenRoot(s.dir)
	s.Require().NoError(err)
	s.T().Cleanup(func() { _ = root.Close() })
	return root
}

func (s *EndIndexSuite) dayPath(day string) string {
	return filepath.Join(s.dir, day+fileExt)
}

func (s *EndIndexSuite) countIn(day, id string) int {
	data, err := os.ReadFile(s.dayPath(day))
	if errors.Is(err, fs.ErrNotExist) {
		return 0
	}
	s.Require().NoError(err)
	return strings.Count(string(data), `"id":"`+id+`"`)
}

func (s *EndIndexSuite) writeDay(day string, lines ...[]byte) {
	s.Require().NoError(os.MkdirAll(s.dir, dirMode))
	var buf bytes.Buffer
	for _, l := range lines {
		buf.Write(l)
		buf.WriteByte('\n')
	}
	s.Require().NoError(os.WriteFile(s.dayPath(day), buf.Bytes(), fileMode))
}
