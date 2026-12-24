package redact

import (
	"strings"
	"testing"
)

const (
	escapingMask = "<>&"
	nestedSecret = "SECRETVAL1"
)

type nestedShape struct {
	name   string
	mask   string
	values []string
}

// nestedShapes are the masks and registries that allocated most for a JSON
// string that holds a document that holds a string of credentials, wrapped in
// several rounds of string encoding.
func nestedShapes() []nestedShape {
	return []nestedShape{
		{"mask 9 x <, one value", strings.Repeat("<", 9), []string{nestedSecret}},
		{"mask <>&, escaping values", escapingMask, []string{"a\"b<c", "\u2028", "\xff"}},
		{"mask quote", "\"", nil},
		{"mask backslash", "\\", nil},
		{"mask 65 x <", strings.Repeat("<", sanitizeJSONDirectMask+1), []string{nestedSecret}},
		{"mask 1000 x M", strings.Repeat("M", 1000), []string{nestedSecret}},
		{"mask 1000 x quote", strings.Repeat("\"", 1000), nil},
	}
}

// nestedStringDoc is a JSON string that holds {"k":"<hits x password=x >"},
// wrapped in levels rounds of string encoding.
func nestedStringDoc(t *testing.T, hits, levels int) []byte {
	t.Helper()
	doc := `{"k":` + mustMarshalString(t, strings.Repeat("password=x ", hits)) + `}`
	for range levels {
		doc = mustMarshalString(t, doc)
	}
	return []byte(doc)
}

// The work of one level is a few passes over its string, so four levels cost
// a small multiple of one, not the power of the passes. The two masks sit on
// both sides of sanitizeJSONDirectMask: the first is redacted as it comes, the
// second is checked with a probe, and the strings nested in either are not.
// TotalAlloc is process wide, so the test runs serially.
//
//nolint:paralleltest // allocation counters are per process
func TestNestedWorkGrowsSlowlyWithTheLevels(t *testing.T) {
	if raceEnabled {
		t.Skip("race instrumentation adds allocation, so the figure does not compare")
	}
	cases := []struct {
		mask  string
		limit float64
	}{
		{strings.Repeat("<", 30), 2.2},
		{strings.Repeat("M", sanitizeJSONDirectMask+1), 3.2},
	}
	for _, c := range cases {
		r := New(Options{Values: []string{nestedSecret}, Mask: c.mask})
		cost := func(levels int) float64 {
			data := nestedStringDoc(t, min(20000, 3000000/(len(c.mask)+3)), levels)
			var worst uint64
			for range nearLimitRuns {
				worst = max(worst, allocatedBy(func() { r.SanitizeJSON(data) }))
			}
			return float64(worst)
		}
		one, four := cost(1), cost(4)
		t.Logf("mask %d bytes: 4 levels cost %.2f times 1 level", len(c.mask), four/one)
		if four > c.limit*one {
			t.Errorf("mask %d bytes: 4 levels allocate %.2f times 1 level, limit %.1f",
				len(c.mask), four/one, c.limit)
		}
	}
}

// Nested documents are redacted from the inside out, so the work must not
// multiply with the levels. Every shape stays under sanitizeJSONNestedBytes.
// TotalAlloc is process wide, so the test runs serially.
//
//nolint:paralleltest // allocation counters are per process
func TestNestedStringDocumentsStayUnderTheDocumentedBound(t *testing.T) {
	if raceEnabled {
		t.Skip("race instrumentation adds allocation, so the figure does not compare")
	}
	for _, shape := range nestedShapes() {
		r := New(Options{Values: shape.values, Mask: shape.mask})
		for levels := 1; levels <= 4; levels++ {
			data := nestedStringDoc(t, 20000, levels)
			var worst uint64
			for range nearLimitRuns {
				worst = max(worst, allocatedBy(func() { r.SanitizeJSON(data) }))
			}
			t.Logf("%s, %d levels, %d input bytes: %.1f MiB", shape.name, levels, len(data),
				float64(worst)/(1<<20))
			if worst > sanitizeJSONNestedBytes {
				t.Errorf("%s, %d levels: %d bytes allocated, bound %d",
					shape.name, levels, worst, uint64(sanitizeJSONNestedBytes))
			}
		}
	}
}
