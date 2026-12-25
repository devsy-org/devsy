package redact

import (
	"runtime"
	"strings"
	"testing"
)

// The live heap after many short records that follow a BEGIN line is no larger
// than after few: the stream keeps nothing per finished record. HeapAlloc is
// process wide, so the test runs serially.
//
//nolint:paralleltest // heap counters are per process
func TestShortRecordsAfterABeginLineRetainNothingPerLine(t *testing.T) {
	const lineCount, growthLimit = 2 << 20, 4 << 20
	stream := openStream(New(Options{}))
	_ = stream.RedactChunk(pemBeginLine + "\n")
	chunk := strings.Repeat("x\n", 32768)
	feed := func(lines int) {
		for range lines / 32768 {
			_ = stream.RedactChunk(chunk)
		}
	}
	feed(1 << 17)
	before := liveHeap()
	feed(lineCount)
	after := liveHeap()
	runtime.KeepAlive(stream)
	if after > before+growthLimit {
		t.Fatalf("live heap grew %d bytes over %d short records", after-before, lineCount)
	}
}

func liveHeap() uint64 {
	var stats runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&stats)
	return stats.HeapAlloc
}
