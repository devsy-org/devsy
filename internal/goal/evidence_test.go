package goal

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

const sharedPatch = "change.patch"

func TestVerificationChecksEachReferenceToASharedPatch(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, sharedPatch)
	require.NoError(t, os.WriteFile(path, []byte("first"), 0o600))
	first, err := hashFile(path)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(path, []byte("second"), 0o600))
	second, err := hashFile(path)
	require.NoError(t, err)
	record := &Record{Gates: []Gate{
		{Name: "paths", Evidence: []Evidence{{Path: sharedPatch, SHA256: first}}},
		{Name: "size", Evidence: []Evidence{{Path: sharedPatch, SHA256: second}}},
	}}
	require.Equal(
		t,
		[]string{"paths: evidence change.patch was changed after the check"},
		evidenceProblems(folderEvidence(dir), record),
	)
	require.NoError(t, os.WriteFile(path, []byte("first"), 0o600))
	require.Equal(
		t,
		[]string{"size: evidence change.patch was changed after the check"},
		evidenceProblems(folderEvidence(dir), record),
	)
	require.NoError(t, os.Remove(path))
	require.Equal(t, []string{
		"paths: evidence change.patch is missing",
		"size: evidence change.patch is missing",
	}, evidenceProblems(folderEvidence(dir), record))
}

func BenchmarkEvidenceProblems(b *testing.B) {
	dir := b.TempDir()
	path := filepath.Join(dir, sharedPatch)
	data := bytes.Repeat([]byte("+line\n"), 16384)
	require.NoError(b, os.WriteFile(path, data, 0o600))
	sum, err := hashFile(path)
	require.NoError(b, err)
	gate := Gate{Evidence: []Evidence{{Path: sharedPatch, SHA256: sum}}}
	for name, gates := range map[string][]Gate{"one": {gate}, "shared": {gate, gate, gate}} {
		b.Run(name, func(b *testing.B) {
			record := &Record{Gates: gates}
			b.ReportAllocs()
			for b.Loop() {
				if problems := evidenceProblems(folderEvidence(dir), record); len(problems) > 0 {
					b.Fatal(problems)
				}
			}
		})
	}
}
