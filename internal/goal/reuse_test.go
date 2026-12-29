package goal

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestReuseChecksTheEvidenceBeforeReturningAResult(t *testing.T) {
	f, task := newSourceFixture(t)
	record := f.run(task, nil)
	wantOutcome(t, record, OutcomeDelivered)
	path := filepath.Join(record.EvidenceDir, "attempt-1", "test.log")
	original := f.read(path)
	f.write(path, "edited after the check\n")
	got, err := Run(t.Context(), task, Options{StateDir: f.state})
	require.ErrorContains(t, err, "agent verify")
	require.ErrorContains(t, err, "test.log")
	require.Nil(t, got)
	require.Equal(t, "edited after the check\n", f.read(path))
	require.Equal(t, record.Commit, f.git(record.Repository, "rev-parse", record.Branch))
	f.write(path, original)
	reused := f.run(task, nil)
	require.True(t, reused.FinishedAt.Equal(record.FinishedAt))
}

func TestReusePreservesRejectedWork(t *testing.T) {
	f, task := newSourceFixture(t)
	task.Agent = "exit 1"
	rejected := f.run(task, nil)
	wantOutcome(t, rejected, OutcomeRejected)
	require.True(t, f.run(task, nil).FinishedAt.Equal(rejected.FinishedAt))
	path := filepath.Join(rejected.EvidenceDir, "attempt-1", "agent.log")
	f.write(path, "later edit")
	_, err := Run(t.Context(), task, Options{StateDir: f.state})
	require.ErrorContains(t, err, "agent.log")
	require.Equal(t, "later edit", f.read(path))
}

func TestReuseRefusesMissingEvidenceBeforeRelease(t *testing.T) {
	f, task := newSourceFixture(t)
	task.Deliver = DeliverMerge
	base := f.main()
	waiting := f.run(task, nil)
	require.Equal(t, awaitingRelease, waiting.Awaiting)
	path := filepath.Join(waiting.EvidenceDir, "attempt-1", "test.log")
	require.NoError(t, os.Remove(path))
	for _, approved := range []bool{false, true} {
		got, err := Run(t.Context(), task, Options{StateDir: f.state, ReleaseApproved: approved})
		require.ErrorContains(t, err, "is missing")
		require.Nil(t, got)
		require.Equal(t, base, f.main())
		require.NoFileExists(t, journalPath(f.state, task.ID))
		require.NoFileExists(t, path)
	}
	fresh, err := Run(t.Context(), task, Options{StateDir: f.state, Fresh: true})
	require.NoError(t, err)
	require.Equal(t, awaitingRelease, fresh.Awaiting)
	require.FileExists(t, path)
	require.Equal(t, base, f.main())
}
