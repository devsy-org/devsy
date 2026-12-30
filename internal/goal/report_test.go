package goal

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/stretchr/testify/require"
)

func TestReadPreviewBoundaries(t *testing.T) {
	tests := []struct {
		name      string
		input     []byte
		truncated bool
	}{
		{name: "below", input: bytes.Repeat([]byte("a"), reportTextLimit-1)},
		{name: "exact", input: bytes.Repeat([]byte("a"), reportTextLimit)},
		{name: "extra byte", input: bytes.Repeat([]byte("a"), reportTextLimit+1), truncated: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got := readPreview(bytes.NewReader(test.input))
			if truncated := strings.Contains(got, "... cut;"); truncated != test.truncated {
				t.Fatalf("truncated = %v, want %v", truncated, test.truncated)
			}
			if !test.truncated && got != string(test.input) {
				t.Fatalf("preview length = %d, want %d", len(got), len(test.input))
			}
		})
	}
}

func TestReadPreviewClippedUTF8(t *testing.T) {
	input := append(bytes.Repeat([]byte("a"), reportTextLimit-1), []byte("€tail")...)
	got := readPreview(bytes.NewReader(input))
	if !utf8.ValidString(got) {
		t.Fatal("preview is not valid UTF-8")
	}
	if !strings.Contains(got, "�\n... cut;") {
		t.Fatal("preview does not mark the clipped rune")
	}
}

func TestReadPreviewLimitsReaderInput(t *testing.T) {
	reader := strings.NewReader(strings.Repeat("a", 8*reportTextLimit))
	got := readPreview(reader)
	require.Equal(t, int64(reportTextLimit+1), reader.Size()-int64(reader.Len()))
	if !strings.HasSuffix(got, "\n... cut; the whole file is in the evidence folder") {
		t.Fatal("large preview was not marked as cut")
	}
}

func TestReadTextMissingFileAndPreservesEvidence(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "change.patch")
	if got := readText(path); got != "" {
		t.Fatalf("missing file preview = %q, want empty", got)
	}
	content := strings.Repeat("a", reportTextLimit) + "end of patch"
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	preview := readText(path)
	require.Contains(t, preview, "... cut;")
	require.NotContains(t, preview, "end of patch")
	stored, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	require.Equal(t, content, string(stored))
}
