package redact

import (
	"strings"
	"testing"
)

// TestStreamQueueKeepsFewSpentRecords checks the compaction bound: after every
// write the spent records are less than half the slice, so memory follows the
// pending records and not the length of the stream.
func TestStreamQueueKeepsFewSpentRecords(t *testing.T) {
	t.Parallel()
	const n = 300
	r := New(Options{Values: []string{strings.Repeat("x\n", n) + "q"}})
	stream := openStream(r)
	for i := range 6 * n {
		_ = stream.RedactChunk("x\n")
		if stream.head*2 > len(stream.records) {
			t.Fatalf("line %d: %d spent of %d records", i, stream.head, len(stream.records))
		}
	}
	if pending := len(stream.records) - stream.head; pending < n/2 || pending > 2*n+2 {
		t.Fatalf("%d records pending, want about %d", pending, n)
	}
	_ = stream.Flush()
	if len(stream.records) != 0 || stream.head != 0 {
		t.Fatalf("Flush left %d records, head %d", len(stream.records), stream.head)
	}
}

// TestStreamQueueMovesFewRecords counts the records that compaction copies:
// the total stays below the records written, so the work per record is
// constant and not the size of the queue.
func TestStreamQueueMovesFewRecords(t *testing.T) {
	t.Parallel()
	const n, writes = 300, 6 * 300
	r := New(Options{Values: []string{strings.Repeat("x\n", n) + "q"}})
	stream := openStream(r)
	for range writes {
		_ = stream.RedactChunk("x\n")
	}
	if stream.moved == 0 || stream.moved > writes {
		t.Fatalf("compaction moved %d records for %d writes", stream.moved, writes)
	}
}
