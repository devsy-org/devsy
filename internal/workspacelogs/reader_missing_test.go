package workspacelogs

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestReadMissingTrailingHistory(t *testing.T) {
	for _, missing := range []string{"directory", "tail"} {
		for _, hook := range []string{"", hookCreate} {
			t.Run(missing+"/"+hook, func(t *testing.T) {
				s, _ := newTestStore(t)
				runID := newRun(t, s, "uid")
				pid := newProducer(t, s, runID)
				other := newProducer(t, s, runID)
				seq := newSeq(runID, pid)
				inv := NewID()
				mustAppend(t, s,
					seq.invocation(inv, hookCreate, InvocationRunning),
					seq.invocation(inv, hookCreate, InvocationFailed),
					seq.terminal(true),
				)
				otherSeq := newSeq(runID, other)
				mustAppend(t, s,
					otherSeq.invocation(NewID(), hookCreate, InvocationSucceeded),
					otherSeq.terminal(true),
				)
				require.NoError(t, s.SetCommandState(runID, CommandSucceeded))
				fixture := missingHistory{store: s, runID: runID, producer: pid, other: other}
				fixture.remove(t, missing)
				fixture.checkPages(t, ReadRequest{RunID: runID, Hook: hook, Limit: 1})
				verdict, err := s.Verdict(t.Context(), runID)
				require.NoError(t, err)
				assert.False(t, verdict.Complete)
				assert.False(t, verdict.Passed)
			})
		}
	}
}

type missingHistory struct {
	store    *Store
	runID    string
	producer string
	other    string
}

func (f missingHistory) remove(t *testing.T, missing string) {
	t.Helper()
	dir, err := f.store.producerDir(f.runID, f.producer)
	require.NoError(t, err)
	if missing == "directory" {
		require.NoError(t, os.RemoveAll(dir))
		return
	}
	path := filepath.Join(dir, segmentName(1))
	data, err := os.ReadFile(path) //nolint:gosec // path is inside the test store
	require.NoError(t, err)
	end := bytes.IndexByte(data, '\n') + 1
	require.Positive(t, end)
	err = os.WriteFile(path, data[:end], filePerm) //nolint:gosec // path is inside the test store
	require.NoError(t, err)
}

func (f missingHistory) checkPages(t *testing.T, req ReadRequest) {
	t.Helper()
	seen := map[string]map[uint64]bool{}
	var gaps, otherRecords int
	for page := 0; ; page++ {
		require.Less(t, page, 20, "pagination must terminate")
		resp, err := f.store.Read(req)
		require.NoError(t, err)
		require.LessOrEqual(t, len(resp.Records), 1)
		for _, rec := range resp.Records {
			if seen[rec.ProducerID] == nil {
				seen[rec.ProducerID] = map[uint64]bool{}
			}
			assert.False(t, seen[rec.ProducerID][rec.Sequence])
			seen[rec.ProducerID][rec.Sequence] = true
			if rec.Condition == ConditionRetentionGap {
				assert.Equal(t, 1, otherRecords, "a stalled producer must not interrupt refresh")
				gaps++
				assert.Equal(t, f.producer, rec.ProducerID)
			}
			if rec.ProducerID == f.other && rec.Kind == KindInvocation {
				otherRecords++
			}
		}
		req.After = resp.NextCursor
		if !resp.HasMore {
			assert.False(t, resp.Complete)
			break
		}
	}
	assert.Equal(t, 1, gaps)
	assert.Equal(t, 1, otherRecords)
	again, err := f.store.Read(req)
	require.NoError(t, err)
	assert.Empty(t, again.Records)
	assert.False(t, again.Complete)
	assert.False(t, again.HasMore)
}

func TestReadRecoversActiveTailOnNextPoll(t *testing.T) {
	s, _ := newTestStore(t)
	run := newRun(t, s, uidA)
	first, second := newProducer(t, s, run), newProducer(t, s, run)
	seq := newSeq(run, first)
	mustAppend(t, s, seq.invocation(NewID(), hookCreate, InvocationFailed), seq.terminal(true))
	dir, err := s.producerDir(run, first)
	require.NoError(t, err)
	require.NoError(t, os.Rename(dir, dir+".offline"))
	page, err := s.Read(ReadRequest{RunID: run})
	require.NoError(t, err)
	require.True(t, page.Active)
	require.Empty(t, page.Records)

	require.NoError(t, os.Rename(dir+".offline", dir))
	mustAppend(t, s, newSeq(run, second).terminal(true))
	final, err := s.Read(ReadRequest{RunID: run, After: page.NextCursor})
	require.NoError(t, err)
	require.True(t, final.Complete)
	require.Len(t, final.Records, 3)
	assert.Equal(t, InvocationFailed, final.Records[0].State)
}

func TestReadParentClosedChildWithoutRecords(t *testing.T) {
	s, _ := newTestStore(t)
	run := newRun(t, s, uidA)
	parent := newSeq(run, newProducer(t, s, run))
	child := parent.rec(Record{
		Kind: KindProducer, ProducerState: ProducerTerminal, ChildProducerID: NewID(),
	})
	mustAppend(t, s, child, parent.terminal(true))
	page, err := s.Read(ReadRequest{RunID: run})
	require.NoError(t, err)
	assert.True(t, page.Complete)
	assert.Len(t, page.Records, 2)
}

func TestReadMissingLegacyTerminalProducer(t *testing.T) {
	s, _ := newTestStore(t)
	run := newRun(t, s, uidA)
	pid := newProducer(t, s, run)
	mustAppend(t, s, newSeq(run, pid).terminal(true))
	require.NoError(t, s.SetCommandState(run, CommandSucceeded))
	m, err := s.Manifest(run)
	require.NoError(t, err)
	m.Producers[0].AppliedSeq = 0
	dir, err := s.runDir(run)
	require.NoError(t, err)
	require.NoError(t, s.writeManifest(dir, m))
	before, err := s.Verdict(t.Context(), run)
	require.NoError(t, err)
	require.True(t, before.Passed)
	require.NoError(t, os.Rename(filepath.Join(dir, producersDir), filepath.Join(dir, "offline")))
	after, err := s.Verdict(t.Context(), run)
	require.NoError(t, err)
	assert.False(t, after.Passed)
	assert.False(t, after.Complete)
}

func TestReadEmptyAndLegacyProducerHistory(t *testing.T) {
	for _, name := range []string{"empty", "legacy"} {
		t.Run(name, func(t *testing.T) {
			s, _ := newTestStore(t)
			runID := newRun(t, s, "uid")
			pid := newProducer(t, s, runID)
			if name == "legacy" {
				mustAppend(t, s, newSeq(runID, pid).terminal(true))
				m, err := s.Manifest(runID)
				require.NoError(t, err)
				m.Producers[0].AppliedSeq = 0
				dir, err := s.runDir(runID)
				require.NoError(t, err)
				require.NoError(t, s.writeManifest(dir, m))
			}
			resp, err := s.Read(ReadRequest{RunID: runID, Limit: 1})
			require.NoError(t, err)
			for _, rec := range resp.Records {
				assert.NotEqual(t, ConditionRetentionGap, rec.Condition)
			}
			assert.False(t, resp.HasMore)
		})
	}
}
