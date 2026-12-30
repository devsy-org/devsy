package goal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestVerifyRefUsesStoredFilesWithoutAWorkingCopy(t *testing.T) {
	f := &fixture{t: t, source: t.TempDir()}
	f.git(f.source, "init", "--bare", "--quiet")
	const id = "saved-check"
	dir := t.TempDir()
	path := filepath.Join(dir, "binary proof")
	require.NoError(t, os.WriteFile(path, []byte{0, 1, 255}, 0o600))
	sum, err := hashFile(path)
	require.NoError(t, err)
	record := Record{
		ID: id, Outcome: OutcomeRejected, EvidenceRef: "refs/devsy/goals/" + id + "/evidence",
		Gates: []Gate{{Name: "check", Evidence: []Evidence{{Path: "binary proof", SHA256: sum}}}},
	}
	data, err := json.Marshal(record)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, recordFile), data, 0o600))
	require.NoError(t, attachEvidence(t.Context(), f.source, dir, &record))
	oid := f.git(f.source, "rev-parse", record.EvidenceRef)
	require.NoError(t, os.WriteFile(path, []byte("new bytes"), 0o600))
	verified, err := VerifyRef(t.Context(), f.source, id)
	require.NoError(t, err)
	require.True(t, verified.Matches)
	require.Equal(t, OutcomeRejected, verified.Outcome)
	require.NoError(t, attachEvidence(t.Context(), f.source, dir, &record))
	changed, err := VerifyRef(t.Context(), f.source, id)
	require.NoError(t, err)
	require.Equal(
		t,
		[]string{"check: evidence binary proof was changed after the check"},
		changed.Problems,
	)
	require.NoError(t, os.Remove(path))
	require.NoError(t, attachEvidence(t.Context(), f.source, dir, &record))
	missing, err := VerifyRef(t.Context(), f.source, id)
	require.NoError(t, err)
	require.Equal(t, []string{"check: evidence binary proof is missing"}, missing.Problems)
	original, err := refEvidence(t.Context(), f.source, oid)("binary proof")
	require.NoError(t, err)
	require.Equal(t, sum, original)
	f.git(f.source, "update-ref", "refs/devsy/goals/other/evidence", oid)
	_, err = VerifyRef(t.Context(), f.source, "other")
	require.ErrorContains(t, err, "does not match")
}

func TestVerifyRefRequiresASavedGoal(t *testing.T) {
	f := &fixture{t: t, source: t.TempDir()}
	f.git(f.source, "init", "--quiet")
	for _, id := range []string{"missing", "../outside", "--help", ""} {
		_, err := VerifyRef(t.Context(), f.source, id)
		require.Error(t, err)
	}
}
