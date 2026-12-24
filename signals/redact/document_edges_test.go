package redact

import (
	"strings"
	"testing"
)

func TestDocumentEdgeWork(t *testing.T) {
	t.Parallel()
	const value = "{{canary:edge-work}}"
	r := New(Options{Values: []string{value}})
	for _, scale := range []int{1, 2, 4} {
		input := strings.Repeat("[]", scale*7500) + value
		docs := scanDocuments(input)
		crosses, work := documentEdgeWork(r.matchLengths(input, len(input)), docs)
		t.Logf("%dx: %d steps", scale, work)
		if crosses || work != 4*scale*7500 {
			t.Fatalf("unexpected edge result: crosses=%v work=%d", crosses, work)
		}
	}
}
