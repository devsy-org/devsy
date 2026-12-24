package redact

import (
	"strings"
	"testing"
)

const (
	pemBeginLine = "-----BEGIN PRIVATE KEY-----"
	pemEndLine   = "-----END PRIVATE KEY-----"
)

// Short records after a BEGIN line cost nothing: 16 MiB of one-byte lines are
// processed in linear time and the record slice does not keep the spent slots.
func TestShortRecordsAfterABeginLineHoldNothingPerLine(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	stream := openStream(r)
	_ = stream.RedactChunk(pemBeginLine + "\n")
	chunk := strings.Repeat("x\n", 32768)
	var lines int
	for range 16 * 16 {
		out := stream.RedactChunk(chunk)
		lines += strings.Count(out, "\n")
		if pending := len(stream.records) - stream.head; pending > 2 || len(stream.line) > 2 {
			t.Fatalf(
				"after %d lines: %d records and %d bytes held",
				lines,
				pending,
				len(stream.line),
			)
		}
	}
	if lines < 16*16*32768-1 {
		t.Fatalf("%d lines out of %d in", lines, 16*16*32768)
	}
	if slots := cap(stream.records); slots > 8 {
		t.Fatalf("%d record slots retained after the block, want a handful", slots)
	}
	if stream.moved > lines {
		t.Fatalf("%d records moved for %d lines, want linear work", stream.moved, lines)
	}
}
