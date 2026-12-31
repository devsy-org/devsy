package goal

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestExportDeliveryPinsVerifiedObjectsAndProtectsOutput(t *testing.T) {
	f, _ := newSourceFixture(t)
	dir := t.TempDir()
	proof := filepath.Join(dir, "result")
	f.write(proof, "passed")
	sum, err := hashFile(proof)
	require.NoError(t, err)
	commit := f.main()
	const id = "portable"
	record := Record{
		ID: id, Writer: "agent", Commit: commit, Outcome: OutcomeDelivered, Attempts: 1,
		EvidenceRef: "refs/devsy/goals/portable/evidence", Gates: []Gate{{
			Attempt: 1, Passed: true, Checker: CheckerHost,
			Evidence: []Evidence{{Path: "result", SHA256: sum}},
		}},
	}
	attach := func(parent string) {
		data, err := json.Marshal(record)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(dir, recordFile), data, 0o600))
		attached := record
		attached.Commit = parent
		require.NoError(t, attachEvidence(t.Context(), f.source, dir, &attached))
	}
	attach(commit)
	out := filepath.Join(t.TempDir(), "change.bundle")
	req := BundleRequest{ID: id, Commit: commit, Output: out}
	checkBundleOutput(t, f, req, record.EvidenceRef)
	req.Output = filepath.Join(t.TempDir(), "refused.bundle")
	refuse := func() {
		_, err := ExportDelivery(t.Context(), f.source, req)
		require.Error(t, err)
		require.NoFileExists(t, req.Output)
	}
	req.Commit = strings.Repeat("b", 40)
	refuse()
	req.Commit = commit
	attach("")
	refuse()
	record.Outcome = OutcomeRejected
	attach(commit)
	refuse()
	record.Outcome = OutcomeDelivered
	f.write(proof, "tampered")
	attach(commit)
	refuse()
}

func checkBundleOutput(t *testing.T, f *fixture, req BundleRequest, ref string) {
	t.Helper()
	refs := f.git(f.source, "show-ref")
	result, err := ExportDelivery(t.Context(), f.source, req)
	require.NoError(t, err)
	require.Equal(t, refs, f.git(f.source, "show-ref"))
	require.Equal(t, ref, result.EvidenceRef)
	original := f.read(req.Output)
	_, err = ExportDelivery(t.Context(), f.source, req)
	require.ErrorIs(t, err, os.ErrExist)
	require.Equal(t, original, f.read(req.Output))
}

func TestExportDeliveryExplainsShallowClones(t *testing.T) {
	f, _ := newSourceFixture(t)
	tip := f.main()
	next := strings.TrimSpace(f.git(f.source, "-c", "user.name=t", "-c", "user.email=t@example.com",
		"commit-tree", tip+"^{tree}", "-p", tip, "-m", "next"))
	f.git(f.source, "update-ref", "HEAD", next)
	shallow := filepath.Join(t.TempDir(), "shallow")
	f.git(f.source, "clone", "--quiet", "--depth=1", "file://"+filepath.ToSlash(f.source), shallow)
	req := BundleRequest{
		ID:     "portable",
		Commit: strings.Repeat("a", 40),
		Output: filepath.Join(t.TempDir(), "change.bundle"),
	}
	_, err := ExportDelivery(t.Context(), shallow, req)
	require.ErrorContains(t, err, "git fetch --unshallow")
	require.NoFileExists(t, req.Output)
}
