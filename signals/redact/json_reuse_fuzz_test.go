package redact

import (
	"strings"
	"testing"
)

// FuzzSanitizeJSONReusedProbeOutput looks for a string, a mask and a registry
// for which reusing the probe output of a checked string gives a result other
// than redacting the string a second time with the real mask.
func FuzzSanitizeJSONReusedProbeOutput(f *testing.F) {
	for _, seed := range []string{
		"password=x", "lorem ipsum", nestedSecret + " password=zz", "!", "a\"b\\c<>&", "\xff\xfe",
		pemBeginRSA + "\nabc\n" + pemEndRSA, `{"k":"password=x"}`, `"{\"k\":\"x password=zz\"}"`,
	} {
		f.Add(seed, uint8(0), uint8(1), uint8(1))
	}
	units := []string{"<", "\"", "M", "\u2028a", "!"}
	f.Fuzz(func(t *testing.T, text string, unit, size, levels uint8) {
		mask := strings.Repeat(units[int(unit)%len(units)], 60+int(size)%80)
		for _, values := range reuseValues(mask) {
			reused := New(Options{Values: values, Mask: mask})
			twice := *reused
			twice.noReuse = true
			doc := text
			for range int(levels) % 4 {
				doc = mustMarshalString(t, doc)
			}
			got, want := encodeAny(
				t,
				reused.SanitizeJSON([]byte(doc)),
			), encodeAny(
				t,
				twice.SanitizeJSON([]byte(doc)),
			)
			if got != want || reused.Redact(doc) != twice.Redact(doc) {
				t.Fatalf("mask %d bytes, values %q, doc %q: SanitizeJSON reused %.80q, twice %.80q",
					len(mask), values, doc, got, want)
			}
		}
	})
}
