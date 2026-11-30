//go:build !windows

package audit

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	}
	for _, session := range []string{endSession, ""} {
		e := Event{ID: endFirstID, Type: envelope.AuditSessionEnd, Session: session}
		match := endMatch(keyOfEnd(e.ID, e.Session))
		for _, rec := range records {
			b := []byte(rec)
			legacy := bytes.Contains(b, []byte(e.ID)) && matchesEvent(b, e)
			s.Equal(legacy, match(b), "session %q record %s", session, rec)
		}
	}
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
