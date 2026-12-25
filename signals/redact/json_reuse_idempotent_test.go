package redact

import (
	"strings"
	"testing"
)

// A value that is already the mask, password= and 65 bytes of <, in a text or
// in a string nested 1 to 3 rounds deep: Redact, Redact of that output and
// SanitizeJSON give what they give with the string redacted twice. A second
// Redact is not always a no-op, with a registered value that is the mask; it
// is the same in both paths, and that is what the test pins.
func TestMaskAsTheValueGivesTheSameWithReuseAndTwice(t *testing.T) {
	t.Parallel()
	mask := strings.Repeat("<", sanitizeJSONDirectMask+1)
	for _, values := range [][]string{nil, {"password=" + mask}, {mask}} {
		reused := New(Options{Values: values, Mask: mask})
		twice := *reused
		twice.noReuse = true
		for levels := 0; levels <= 3; levels++ {
			input := wrapString(t, "password="+mask, levels)
			first, firstTwice := reused.Redact(input), twice.Redact(input)
			if first != firstTwice {
				t.Errorf(
					"values %q, %d levels: Redact reused %.60q, twice %.60q",
					values,
					levels,
					first,
					firstTwice,
				)
			}
			again, againTwice := reused.Redact(first), twice.Redact(firstTwice)
			if again != againTwice {
				t.Errorf(
					"values %q, %d levels: second Redact reused %.60q, twice %.60q",
					values,
					levels,
					again,
					againTwice,
				)
			}
			if again != first {
				t.Logf(
					"values %q, %d levels: a second Redact changes the output, in both paths",
					values,
					levels,
				)
			}
			got, want := encodeAny(
				t,
				reused.SanitizeJSON([]byte(input)),
			), encodeAny(
				t,
				twice.SanitizeJSON([]byte(input)),
			)
			if got != want {
				t.Errorf(
					"values %q, %d levels: SanitizeJSON reused %.60q, twice %.60q",
					values,
					levels,
					got,
					want,
				)
			}
		}
	}
}
