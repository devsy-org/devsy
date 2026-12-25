package redact

import (
	"fmt"
	"strings"
	"testing"
)

const aliasBudgetLimit = 64 << 20

func aliasObject(n int) []byte {
	var b strings.Builder
	b.WriteByte('{')
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, `"regsecret-%04d":0`, i)
	}
	b.WriteByte('}')
	return []byte(b.String())
}

// Keys that all read as the mask get aliases of the mask's length. The aliases
// are charged before they are built, so the call stops with the output marker
// long before it holds a copy of the mask for each key.
//
//nolint:paralleltest // allocation is counted per process
func TestAliasesOfALongMaskAreChargedBeforeTheyAreBuilt(t *testing.T) {
	r := New(Options{Values: []string{regsecretWord}, Mask: strings.Repeat("M", 65536)})
	data := aliasObject(1200)
	var out any
	allocated := allocatedBy(func() { out = r.SanitizeJSON(data) })
	if out != sanitizeJSONOverRender {
		t.Fatalf("got %.80v, want the output marker", out)
	}
	t.Logf("allocated %.1f MiB", float64(allocated)/(1<<20))
	if allocated > aliasBudgetLimit {
		t.Fatalf("allocated %d MiB, limit %d MiB", allocated>>20, aliasBudgetLimit>>20)
	}
}

// The key tables of a small object stay on the stack: 16,383 one-key objects
// allocate about 15 MiB, and tables that escape to the heap add 9 MiB.
//
//nolint:paralleltest // allocation is counted per process
func TestSmallObjectKeyTablesStayOffTheHeap(t *testing.T) {
	r := New(Options{})
	data := []byte("[" + strings.Repeat(`{"a":1},`, sanitizeJSONMembers-1) + "1]")
	allocated := allocatedBy(func() { r.SanitizeJSON(data) })
	t.Logf("allocated %.1f MiB", float64(allocated)/(1<<20))
	if limit := uint64(20 << 20); allocated > limit {
		t.Fatalf("allocated %d MiB, limit %d MiB", allocated>>20, limit>>20)
	}
}
