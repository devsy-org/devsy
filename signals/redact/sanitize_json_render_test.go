package redact

import (
	"fmt"
	"strings"
	"testing"
)

type renderShape struct {
	name   string
	mask   string
	values []string
	input  string
	// withheld is the expected result: the output marker or a document.
	withheld bool
}

func renderShapes() []renderShape {
	registry := make([]string, 20000)
	for i := range registry {
		registry[i] = fmt.Sprintf("regval-%05d-xyz", i)
	}
	pemMember := func(n int) string {
		var b strings.Builder
		b.WriteString(`["-----BEGIN PRIVATE KEY-----",{`)
		for i := range n {
			if i > 0 {
				b.WriteByte(',')
			}
			fmt.Fprintf(&b, `"k%d":1`, i)
		}
		b.WriteString("}]")
		return b.String()
	}
	pemArray := `["-----BEGIN PRIVATE KEY-----",` + strings.Repeat("1,", 65000) + "1]"
	canaries := "[" + strings.Repeat(`"CANARY",`, 9000) + "0]"
	late := `["----",` + strings.Repeat("1,", 65533) + `"regval-00001-xyz"]`
	tokens := `["` + strings.Repeat("token=x ", 25000) + `"]`
	midStrings := "[" + strings.TrimSuffix(
		strings.Repeat(`"`+strings.Repeat("token=x ", 300)+`",`, 50),
		",",
	) + "]"
	long := strings.Repeat("M", 8192)
	thousand := strings.Repeat("M", 1000)
	return []renderShape{
		{"late registered hit after a dash word", "", registry, late, false},
		{"registered strings, 8 KiB mask", long, []string{"CANARY"}, canaries, true},
		{"array after BEGIN, 1000-byte mask", thousand, nil, pemArray, true},
		{"array after BEGIN, default mask", "", nil, pemArray, false},
		{"16,000 members after BEGIN, 1000-byte mask", thousand, nil, pemMember(16000), true},
		{"registered strings, 1000-byte mask", thousand, []string{"CANARY"}, canaries, true},
		{"one string of key=value pairs, 8 KiB mask", long, nil, tokens, true},
		{"one string of key=value pairs, default mask", "", nil, tokens, false},
		{"fifty strings that each fit, 8 KiB mask", long, nil, midStrings, true},
	}
}

// The allocation of one call is under the 64 MiB bound for every mask length,
// and under sanitizeJSONFactor bytes per input byte at the default mask. The
// largest of three runs counts, because allocation varies between runs.
//
//nolint:paralleltest // allocation counters are per process
func TestSanitizeJSONRenderedOutputIsBounded(t *testing.T) {
	for _, shape := range renderShapes() {
		r := New(Options{Mask: shape.mask, Values: shape.values})
		data := []byte(shape.input)
		var worst uint64
		for range 3 {
			worst = max(worst, allocatedBy(func() { r.SanitizeJSON(data) }))
		}
		t.Logf("%s: %.1f MiB, %.0f bytes per input byte", shape.name,
			float64(worst)/(1<<20), float64(worst)/float64(len(data)))
		got := r.SanitizeJSON(data)
		if marker := got == sanitizeJSONOverRender; marker != shape.withheld {
			t.Errorf("%s: output marker is %v, want %v", shape.name, marker, shape.withheld)
		}
		if worst > sanitizeJSONBytes {
			t.Errorf("%s: %d bytes allocated, bound %d", shape.name, worst, sanitizeJSONBytes)
		}
		if shape.mask == "" && worst > sanitizeJSONFactor*uint64(len(data)) {
			t.Errorf("%s: %d bytes for %d input bytes is over %d per byte",
				shape.name, worst, len(data), sanitizeJSONFactor)
		}
	}
}
