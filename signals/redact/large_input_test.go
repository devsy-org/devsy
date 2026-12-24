package redact

import (
	"strings"
	"testing"
)

const (
	largeCanary = "cnry-large-q7Zk4mP2xW9v"
	largeLine   = "ordinary log line without credentials\n"
)

func largeFill(size int) string {
	return strings.Repeat(largeLine, size/len(largeLine)+1)[:size]
}

// largeWith plants text in a large input at each offset.
func largeWith(size int, offsets []int, text string) string {
	fill := largeFill(size)
	var out strings.Builder
	last := 0
	for _, offset := range offsets {
		out.WriteString(fill[last:offset])
		out.WriteString(text)
		last = offset
	}
	out.WriteString(fill[last:])
	return out.String()
}

// Keep the registered value close to several 64 KiB boundaries.
func largeOffsets(size int) []int {
	return []int{
		0, 1, streamLineLimit - len(largeCanary)/2, streamLineLimit, streamLineLimit + 1,
		7*streamLineLimit - 3, size / 2, size - len(largeCanary),
	}
}

func TestLargeRegisteredValueAcrossChunkEdge(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{largeCanary}})
	const size = 768 << 10
	for _, offset := range largeOffsets(size) {
		input := largeWith(size, []int{offset}, " value "+largeCanary+" ")
		want := strings.Replace(input, largeCanary, r.Mask(), 1)
		if got := r.Redact(input); got != want {
			t.Fatalf("expected only the registered value at offset %d to be masked", offset)
		}
	}
}
