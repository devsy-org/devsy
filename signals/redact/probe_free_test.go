package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

func fullAlphabetRegistries() map[string][]string {
	singles := make([]string, 0, len(probeChars))
	for i := range len(probeChars) {
		singles = append(singles, string(probeChars[i]))
	}
	return map[string][]string{
		"whole alphabet as one value": {probeChars},
		"every byte as a value":       singles,
		"one byte":                    {"!"},
	}
}

// A string that needs no mask comes back as it was, whatever the mask length
// and the registered values: an empty probe alphabet says nothing about the
// size of the output.
func TestCleanStringsPassWithoutAProbe(t *testing.T) {
	t.Parallel()
	strs := []string{
		"unchanged", "a<b>c&d", "line\nbreak \"quoted\" back\\slash",
		"\u2028 and \u2029", strings.Repeat("plain text ", 2000),
	}
	for name, values := range fullAlphabetRegistries() {
		for _, maskLen := range []int{1, 1000, sanitizeJSONMaskMax, sanitizeJSONMaskMax + 1} {
			r := New(Options{Mask: strings.Repeat("M", maskLen), Values: values})
			for _, s := range strs {
				if r.matchesString(s) {
					continue
				}
				doc := mustMarshalString(t, s)
				if got := r.SanitizeJSON([]byte(doc)); got != s {
					t.Errorf("%s mask %d %.30q: got %.60q", name, maskLen, s, got)
				}
			}
		}
	}
}

// With no probe, a string that needs masks is counted from its spans: it
// passes when the masks fit and is withheld when they do not. A string that is
// itself a registered hit comes back as one mask.
func TestMaskedStringsAreCountedWithoutAProbe(t *testing.T) {
	t.Parallel()
	const text = "a password=zz b"
	for name, values := range fullAlphabetRegistries() {
		small := New(Options{Mask: "[x]", Values: values})
		if got, want := small.SanitizeJSON(
			[]byte(mustMarshalString(t, text)),
		), small.Redact(
			text,
		); got != want {
			t.Errorf("%s: short mask gave %.60q, want %.60q", name, got, want)
		}
		longMask := strings.Repeat("M", sanitizeJSONMaskMax)
		long := New(Options{Mask: longMask, Values: values})
		many := strings.Repeat("password=zz ", 200)
		want := any(sanitizeJSONOverRender)
		if long.matchesString(many) {
			want = longMask
		}
		if got := long.SanitizeJSON([]byte(mustMarshalString(t, many))); got != want {
			t.Errorf("%s: 200 masks of 64 KiB gave %.60q", name, got)
		}
		huge := New(Options{Mask: strings.Repeat("M", sanitizeJSONMaskMax+1), Values: values})
		if got := huge.SanitizeJSON(
			[]byte(mustMarshalString(t, text)),
		); got != sanitizeJSONOverRender {
			t.Errorf("%s: a mask over 64 KiB gave %.60q", name, got)
		}
	}
}

func mustMarshalString(t *testing.T, s string) string {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
