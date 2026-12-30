//go:build !windows

package audit

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/devsy-org/devsy/signals/envelope"
	"github.com/stretchr/testify/suite"
)

const (
	readerFutureDay   = "2026-11-24"
	readerSession     = "p-test-pool-keepkeepke"
	readerFragment    = `{"torn":`
	readerFirstRecord = `{"n":1}`
	readerSource      = "pool"
)

type ReaderSuite struct {
	suite.Suite
	dir string
	now time.Time
}

func TestReaderSuite(t *testing.T) {
	suite.Run(t, new(ReaderSuite))
}

func (s *ReaderSuite) SetupTest() {
	s.dir = s.T().TempDir()
	s.now = time.Date(2026, time.November, 22, 20, 0, 0, 0, time.FixedZone("west", -8*60*60))
}

func (s *ReaderSuite) TestDayAndFileOrder() {
	future := s.appendEvent(readerFutureDay, "p-test-pool-futurefutu", s.now.AddDate(0, 0, 1))
	first := s.appendEvent(dayOne, "p-test-pool-firstfirst", s.now.AddDate(0, 0, -1))
	today := s.appendEvent(dayTwo, "p-test-pool-todaytoday", s.now)
	second := s.appendEvent(dayOne, "p-test-pool-secondseco", s.now.AddDate(0, 0, -1))
	s.Require().
		NoError(os.WriteFile(filepath.Join(s.dir, "notes.jsonl"), []byte("ignore"), fileMode))
	got, err := s.scan(ReaderFilter{})
	s.Require().NoError(err)
	s.Equal([]string{first, second, today, future}, got)
}

func (s *ReaderSuite) TestSessionFilter() {
	first := s.appendEvent(dayTwo, readerSession, s.now)
	s.appendEvent(dayTwo, "p-test-pool-ignoreigno", s.now)
	last := s.appendEvent(readerFutureDay, readerSession, s.now.AddDate(0, 0, 1))
	got, err := s.scan(ReaderFilter{Session: readerSession})
	s.Require().NoError(err)
	s.Equal([]string{first, last}, got)
}

func (s *ReaderSuite) TestSinceKeepsMatchingTimestampInEarlierDayFile() {
	earlierFile := s.appendEvent(dayOne, readerSession, s.now.Add(time.Second))
	s.appendEvent(dayTwo, readerSession, s.now.Add(-time.Second))
	s.appendEvent(dayTwo, "p-test-pool-ignoresess", s.now)
	want := s.appendEvent(dayTwo, readerSession, s.now)
	got, err := s.scan(ReaderFilter{Session: readerSession, Since: &s.now})
	s.Require().NoError(err)
	s.Equal([]string{earlierFile, want}, got)
}

func (s *ReaderSuite) TestWindowMatchesTimestampsInFileOrder() {
	until := s.now.Add(time.Second)
	s.appendEvent(dayOne, readerSession, until)
	inside := s.appendEvent(dayOne, readerSession, s.now.Add(time.Millisecond))
	s.appendEvent(dayTwo, "p-test-pool-ignoresess", s.now)
	s.appendEvent(readerFutureDay, readerSession, s.now.Add(-time.Millisecond))
	start := s.appendEvent(readerFutureDay, readerSession, s.now)
	got, err := s.scan(ReaderFilter{Session: readerSession, Since: &s.now, Until: &until})
	s.Require().NoError(err)
	s.Equal([]string{inside, start}, got)
}

func (s *ReaderSuite) TestUntilValidatesRecordsOutsideTheWindow() {
	first := s.appendEvent(dayTwo, readerSession, s.now.Add(-time.Second))
	outside := s.appendEvent(readerFutureDay, readerSession, s.now.Add(time.Second))
	bad := strings.Replace(outside, `{"v":1`, `{"extra":1,"v":1`, 1)
	s.Require().NotEqual(outside, bad)
	s.writeDay(readerFutureDay, outside+"\n"+bad+"\n")
	got, err := s.scan(ReaderFilter{Until: &s.now})
	s.Require().ErrorIs(err, errReaderInvalidRecord)
	s.checkLocation(err, readerFutureDay, len(outside)+1)
	s.Equal([]string{first}, got)
}

func (s *ReaderSuite) TestInvalidEnvelopeFailsEvenForNonmatchingSession() {
	const canary = "private-timestamp-canary"
	first := s.appendEvent(dayTwo, readerSession, s.now)
	bad, err := json.Marshal(envelope.Envelope{Session: "ignore", TS: canary})
	s.Require().NoError(err)
	s.writeDay(dayTwo, first+"\n"+string(bad)+"\n")
	got, err := s.scan(ReaderFilter{Session: readerSession, Since: &s.now})
	s.Require().ErrorContains(err, "not a valid audit envelope")
	s.NotContains(err.Error(), canary)
	s.checkLocation(err, dayTwo, len(first)+1)
	s.Equal([]string{first}, got)
}

func (s *ReaderSuite) TestDecodeErrorsDoNotEchoRecordValues() {
	const canary = "918273645"
	base := s.appendEvent(dayTwo, readerSession, s.now)
	for name, bad := range map[string]string{
		"unknown source":    strings.Replace(base, `"src":"pool"`, `"src":"x`+canary+`"`, 1),
		"unlisted data key": strings.Replace(base, `"devsy.request.outcome"`, `"k`+canary+`"`, 1),
		"data number":       strings.Replace(base, `"devsy.request.outcome":"new"`, `"devsy.request.outcome":918273645`, 1),
	} {
		s.Require().NotEqual(base, bad, name)
		s.writeDay(dayTwo, bad+"\n")
		got, err := s.scan(ReaderFilter{Session: readerSession})
		s.Require().ErrorContains(err, "not a valid audit envelope", name)
		s.NotContains(err.Error(), canary, name)
		s.checkLocation(err, dayTwo, 0)
		s.Empty(got, name)
	}
}

func (s *ReaderSuite) TestFilteredReadRefusesRecordsThatFailValidation() {
	base := s.appendEvent(dayTwo, readerSession, s.now)
	tsKey := `"ts":"` + envelope.FormatTime(s.now) + `"`
	for name, bad := range map[string]string{
		"valid log":       s.logRecord(readerSession),
		"unknown source":  strings.Replace(base, `"src":"pool"`, `"src":"nope"`, 1),
		"unknown field":   strings.Replace(base, `{"v":1`, `{"extra":1,"v":1`, 1),
		"data not listed": strings.Replace(base, `"devsy.request.outcome":"new"`, `"devsy.request.outcome":"bogus"`, 1),
		"offset time":     strings.Replace(base, tsKey, `"ts":"2026-11-22T10:15:03+01:00"`, 1),
	} {
		s.Require().NotEqual(base, bad, name)
		s.writeDay(dayTwo, bad+"\n")
		got, err := s.scan(ReaderFilter{Session: readerSession})
		s.Require().ErrorContains(err, "not a valid audit envelope", name)
		s.checkLocation(err, dayTwo, 0)
		s.Empty(got, name)
		got, err = s.scan(ReaderFilter{})
		s.Require().NoError(err, name)
		s.Equal([]string{bad}, got, name)
	}
}

func (s *ReaderSuite) TestOpaqueRecordIsNotDecodedWithoutFilters() {
	const record = `{"v": "not an envelope", "number": 1e999 }`
	s.writeDay(dayTwo, record+"\n")
	got, err := s.scan(ReaderFilter{})
	s.Require().NoError(err)
	s.Equal([]string{record}, got)
}

func (s *ReaderSuite) TestNewestDayTornTailIsSilent() {
	s.writeDay(dayOne, readerFirstRecord+"\n")
	s.writeDay(readerFutureDay, "{}\n"+readerFragment)
	s.Require().NoError(os.WriteFile(filepath.Join(s.dir, "z.txt"), nil, fileMode))
	got, warnings, err := s.scanWithWarnings(ReaderFilter{})
	s.Require().NoError(err)
	s.Empty(warnings)
	s.Equal([]string{readerFirstRecord, "{}"}, got)
}

func (s *ReaderSuite) TestOlderDayTornTailWarnsAndContinues() {
	s.writeDay(dayOne, "{}\n"+readerFragment)
	s.writeDay(dayTwo, "{\"n\":2}\n"+readerFragment)
	s.writeDay(readerFutureDay, "{\"n\":3}\n"+readerFragment)
	got, warnings, err := s.scanWithWarnings(ReaderFilter{})
	s.Require().NoError(err)
	s.Require().Len(warnings, 2)
	s.checkLocation(warnings[0], dayOne, len("{}\n"))
	s.checkLocation(warnings[1], dayTwo, len("{\"n\":2}\n"))
	s.Equal([]string{"{}", `{"n":2}`, `{"n":3}`}, got)
}

func (s *ReaderSuite) TestFilesWithNoNewlines() {
	s.writeDay(dayOne, readerFragment)
	s.writeDay(dayTwo, readerFragment)
	got, warnings, err := s.scanWithWarnings(ReaderFilter{Since: &s.now})
	s.Require().NoError(err)
	s.Empty(got)
	s.Require().Len(warnings, 1)
	s.checkLocation(warnings[0], dayOne, 0)
}

func (s *ReaderSuite) TestNewestDayMalformedLineStopsAtOffset() {
	for _, bad := range []string{"", "[]", `{"cut":`, "{\r}", " {}"} {
		s.Run(fmt.Sprintf("%q", bad), func() {
			const prefix = "{ \"x\": 1 }\n{}\n"
			s.writeDay(dayTwo, prefix+bad+"\n{}\n")
			got, warnings, err := s.scanWithWarnings(ReaderFilter{})
			s.Require().Error(err)
			s.Empty(warnings)
			s.checkLocation(err, dayTwo, len(prefix))
			s.Equal([]string{`{ "x": 1 }`, "{}"}, got)
		})
	}
}

func (s *ReaderSuite) TestOlderDayMalformedLineStopsAtOffset() {
	s.writeDay(dayOne, "{}\n[]\n")
	s.writeDay(dayTwo, "{\"n\":2}\n")
	got, warnings, err := s.scanWithWarnings(ReaderFilter{})
	s.Require().ErrorIs(err, errLineShape)
	s.Empty(warnings)
	s.checkLocation(err, dayOne, len("{}\n"))
	s.Equal([]string{"{}"}, got)
}

func (s *ReaderSuite) TestLineLimitWithLargeFile() {
	const count = 128
	atLimit := readerPaddedRecord(MaxLineBytes)
	for _, over := range []string{atLimit + " ", strings.Repeat(atLimit, 3)} {
		s.writeDay(dayTwo, strings.Repeat(atLimit+"\n", count)+over+"\n{}\n")
		delivered := 0
		err := s.reader().Scan(ReaderFilter{}, func(record []byte) error {
			s.Len(record, MaxLineBytes)
			delivered++
			return nil
		}, nil)
		s.Require().ErrorIs(err, errLineTooLong)
		s.checkLocation(err, dayTwo, count*(MaxLineBytes+1))
		s.Equal(count, delivered)
	}
}

func (s *ReaderSuite) TestOversizedTornTailIsDiscardedInChunks() {
	for _, size := range []int{MaxLineBytes + 1, 2 * (MaxLineBytes + 2), 3 * MaxLineBytes} {
		fragment := strings.Repeat("x", size)
		s.writeDay(dayOne, fragment)
		s.writeDay(dayTwo, "{}\n"+fragment)
		s.writeDay(readerFutureDay, fragment)
		got, warnings, err := s.scanWithWarnings(ReaderFilter{})
		s.Require().NoError(err)
		s.Require().Len(warnings, 2)
		s.checkLocation(warnings[0], dayOne, 0)
		s.checkLocation(warnings[1], dayTwo, len("{}\n"))
		s.Equal([]string{"{}"}, got)
	}
}

func (s *ReaderSuite) TestSnapshotDoesNotReadRepairedTail() {
	const fragment = `{"old":`
	const replacement = `{"new":123}`
	// An unbounded first buffer fill would retain the entire old fragment.
	first := readerPaddedRecord(MaxLineBytes + 1 - len(fragment))
	path := s.writeDay(dayOne, first+"\n"+fragment)
	st, err := Open(s.dir)
	s.Require().NoError(err)
	st.now = func() time.Time { return s.now.AddDate(0, 0, -1) }
	var got []string
	err = s.reader().Scan(ReaderFilter{}, func(record []byte) error {
		got = append(got, string(record))
		if len(got) == 1 {
			return st.Append([]byte(replacement))
		}
		return nil
	}, nil)
	s.Require().NoError(err)
	s.Require().Len(got, 1)
	s.Equal(first, got[0], "the scan did not emit the first complete record")
	s.Equal(first+"\n"+replacement+"\n", s.readFile(path), "writer did not repair the tail")
}

func (s *ReaderSuite) TestShrinkDuringScanReportsOffset() {
	first := readerPaddedRecord(MaxLineBytes)
	offset := len(first) + 1
	path := s.writeDay(dayOne, first+"\n{}\n")
	delivered := 0
	err := s.reader().Scan(ReaderFilter{}, func([]byte) error {
		delivered++
		return os.Truncate(path, int64(offset))
	}, nil)
	s.Require().ErrorContains(err, "audit file changed while reading")
	s.checkLocation(err, dayOne, offset)
	s.Equal(1, delivered)
}

func (s *ReaderSuite) TestDayRemovedAfterListingIsSkipped() {
	s.writeDay(dayOne, readerFirstRecord+"\n")
	missing := s.writeDay(dayTwo, "{}\n")
	s.writeDay(readerFutureDay, "{\"n\":3}\n")
	var got []string
	err := s.reader().Scan(ReaderFilter{}, func(record []byte) error {
		got = append(got, string(record))
		if len(got) == 1 {
			return os.Remove(missing)
		}
		return nil
	}, func(warning error) {
		s.Fail("unexpected warning", "%v", warning)
	})
	s.Require().NoError(err)
	s.Equal([]string{readerFirstRecord, `{"n":3}`}, got)
}

func (s *ReaderSuite) TestReadsWhileWriterHoldsLock() {
	want := s.appendEvent(dayTwo, "p-test-pool-activeacti", s.now)
	lock, err := newFlock(filepath.Join(s.dir, lockName))
	s.Require().NoError(err)
	s.Require().NoError(lock.Lock())
	defer func() { _ = lock.Close() }()
	reader := s.reader()
	done := make(chan error, 1)
	var got string
	go func() {
		done <- reader.Scan(ReaderFilter{}, func(line []byte) error {
			got = string(line)
			return nil
		}, nil)
	}()
	select {
	case err := <-done:
		s.Require().NoError(err)
		s.Equal(want, got)
	case <-time.After(time.Second):
		s.FailNow("reader waited for writer lock")
	}
}

func (s *ReaderSuite) TestLeavesDirectoryAndFilesUnchanged() {
	const stored = "{ \"a\": 1 }\n{\"torn\":"
	path := s.writeDay(dayTwo, stored)
	then := s.now.Add(-time.Hour)
	s.Require().NoError(os.Chtimes(path, then, then))
	s.Require().NoError(os.Chtimes(s.dir, then, then))
	before := s.modTime(path)
	dirBefore := s.modTime(s.dir)
	syncs := recordSyncs(s.T())
	got, err := s.scan(ReaderFilter{})
	s.Require().NoError(err)
	s.Equal([]string{`{ "a": 1 }`}, got)
	s.Equal(stored, s.readFile(path))
	s.Equal(before, s.modTime(path))
	s.Equal(dirBefore, s.modTime(s.dir))
	s.Empty(*syncs)
	entries, err := os.ReadDir(s.dir)
	s.Require().NoError(err)
	s.Require().Len(entries, 1)
	s.Equal(dayTwo+fileExt, entries[0].Name())
}

func (s *ReaderSuite) TestMissingDirectoryIsNotCreated() {
	missing := filepath.Join(s.dir, "missing")
	_, err := OpenReader(missing)
	s.Require().ErrorIs(err, fs.ErrNotExist)
	s.NoDirExists(missing)
}

func (s *ReaderSuite) TestRegularFileIsNotAnAuditDirectory() {
	path := s.writeDay(dayTwo, "{}\n")
	_, err := OpenReader(path)
	s.ErrorContains(err, "not a directory")
}

func (s *ReaderSuite) TestSymlinkDayIsRefused() {
	target := filepath.Join(s.T().TempDir(), "target")
	s.Require().NoError(os.WriteFile(target, []byte("{}\n"), fileMode))
	s.Require().NoError(os.Symlink(target, filepath.Join(s.dir, dayTwo+fileExt)))
	got, err := s.scan(ReaderFilter{})
	s.Require().ErrorContains(err, "not a regular file")
	s.Require().ErrorContains(err, dayTwo+fileExt)
	s.Empty(got)
}

func (s *ReaderSuite) TestWritableDirectoryIsRefused() {
	for _, access := range []os.FileMode{0o020, 0o002} {
		s.Require().NoError(os.Chmod(s.dir, dirMode|access))
		_, err := OpenReader(s.dir)
		s.ErrorContains(err, "must not be writable")
	}
}

func (s *ReaderSuite) TestScanRechecksDirectoryMode() {
	r := s.reader()
	mode := dirMode | os.FileMode(0o020)
	s.Require().NoError(os.Chmod(s.dir, mode))
	err := r.Scan(ReaderFilter{}, func([]byte) error { return nil }, nil)
	s.ErrorContains(err, "must not be writable")
}

func (s *ReaderSuite) TestForeignDirectoryIsRefused() {
	if os.Geteuid() == 0 {
		s.T().Skip("test requires a non-root user")
	}
	_, err := OpenReader(string(filepath.Separator))
	s.ErrorContains(err, "must be owned by the current user")
}

func (s *ReaderSuite) reader() *Reader {
	r, err := OpenReader(s.dir)
	s.Require().NoError(err)
	return r
}

func (s *ReaderSuite) scan(filter ReaderFilter) ([]string, error) {
	got, _, err := s.scanWithWarnings(filter)
	return got, err
}

func (s *ReaderSuite) scanWithWarnings(filter ReaderFilter) ([]string, []error, error) {
	var got []string
	var warnings []error
	err := s.reader().Scan(filter, func(line []byte) error {
		got = append(got, string(line))
		return nil
	}, func(warning error) {
		warnings = append(warnings, warning)
	})
	return got, warnings, err
}

func (s *ReaderSuite) appendEvent(day, session string, ts time.Time) string {
	st, err := Open(s.dir)
	s.Require().NoError(err)
	dayTime, err := time.Parse(dayLayout, day)
	s.Require().NoError(err)
	st.now = func() time.Time { return dayTime }
	writer, err := NewWriter(st, WriterConfig{
		Pool:          "test-pool",
		Host:          "test-host",
		PolicyVersion: writerTestVersion,
		ConfigVersion: writerTestVersion,
		Now:           func() time.Time { return ts },
	})
	s.Require().NoError(err)
	event := writerTestEvent(envelope.AuditSessionRequest)
	event.Session = session
	s.Require().NoError(writer.Write(event))
	content := strings.TrimSuffix(s.readFile(filepath.Join(s.dir, day+fileExt)), "\n")
	return content[strings.LastIndexByte(content, '\n')+1:]
}

func (s *ReaderSuite) logRecord(session string) string {
	e := envelope.Envelope{
		V: envelope.Version, Kind: envelope.KindLog, Src: readerSource, Session: session,
		TS: envelope.FormatTime(s.now), Level: envelope.LevelInfo, Msg: "hello",
	}
	s.Require().NoError(e.Validate())
	body, err := e.MarshalJSON()
	s.Require().NoError(err)
	return string(body)
}

func (s *ReaderSuite) checkLocation(err error, day string, offset int) {
	s.ErrorContains(
		err,
		fmt.Sprintf("%s at byte offset %d:", filepath.Join(s.dir, day+fileExt), offset),
	)
}

func (s *ReaderSuite) writeDay(day, content string) string {
	path := filepath.Join(s.dir, day+fileExt)
	s.Require().NoError(os.WriteFile(path, []byte(content), fileMode))
	return path
}

func (s *ReaderSuite) readFile(path string) string {
	b, err := os.ReadFile(filepath.Clean(path))
	s.Require().NoError(err)
	return string(b)
}

func (s *ReaderSuite) modTime(path string) time.Time {
	info, err := os.Stat(path)
	s.Require().NoError(err)
	return info.ModTime()
}

func readerPaddedRecord(size int) string {
	return "{" + strings.Repeat(" ", size-2) + "}"
}
