package redact

import (
	"strings"
	"testing"
)

func probeValues() map[string]string {
	var pairs, triples strings.Builder
	for _, a := range []byte(probeChars) {
		for _, b := range []byte(probeChars) {
			pairs.WriteByte(a)
			pairs.WriteByte(b)
		}
	}
	for _, a := range []byte(probeChars) {
		for _, b := range []byte(probeChars) {
			triples.WriteString(string([]byte{a, b, a}))
		}
	}
	return map[string]string{
		"no bytes": "", "short": "hello", "all printable": probeChars + "\"\\<>&",
		"every pair": pairs.String(), "pairs then triples": pairs.String() + triples.String(),
	}
}

// The probe is never in the value, whatever the value holds.
func TestAbsentProbeIsNotInTheValue(t *testing.T) {
	t.Parallel()
	for name, value := range probeValues() {
		probe := absentProbe(value, probeChars)
		if probe == "" || strings.Contains(value, probe) || len(probe) > 3 {
			t.Fatalf("%s: probe %q in a value of %d bytes", name, probe, len(value))
		}
	}
}

func differentBytesIn(probe string) bool {
	for i := range len(probe) {
		if strings.IndexByte(probe[i+1:], probe[i]) >= 0 {
			return false
		}
	}
	return true
}

// A probe with a repeated byte can overlap itself, so text next to a mask could
// make the count of the probe differ from the count of masks.
func TestAbsentProbeHasNoRepeatedByte(t *testing.T) {
	t.Parallel()
	for name, value := range probeValues() {
		if probe := absentProbe(value, probeChars); !differentBytesIn(probe) {
			t.Fatalf("%s: probe %q repeats a byte", name, probe)
		}
	}
}

func adversarialProbeValues() map[string]string {
	const secret = "regsecret-A1"
	var pairs strings.Builder
	for _, a := range []byte(probeChars) {
		for _, b := range []byte(probeChars) {
			pairs.WriteByte(a)
			pairs.WriteByte(b)
		}
	}
	values := map[string]string{}
	for _, edge := range []string{"!", "!!", "!#", "#!", "a", "aa", "aba", "~~~"} {
		values["singles, edge "+edge] = probeChars + edge + secret + edge + secret + edge
		values["pairs, edge "+edge] = pairs.String() + edge + secret + edge + secret + edge
	}
	return values
}

// The count of the probe in the probe output is the count of masks, whatever
// bytes of the probe the text puts next to a mask.
func TestProbeCountIsTheCountOfMasks(t *testing.T) {
	t.Parallel()
	base := New(Options{Values: []string{"regsecret-A1"}})
	for name, value := range adversarialProbeValues() {
		probe := absentProbe(value, probeChars)
		withProbe, withMarker := *base, *base
		withProbe.mask, withMarker.mask = probe, "\x01"
		want := strings.Count(withMarker.Redact(value), "\x01")
		if got := strings.Count(withProbe.Redact(value), probe); want != 2 || got != want {
			t.Fatalf("%s: probe %q counts %d, masks %d", name, probe, got, want)
		}
	}
}

// A string that holds every candidate still passes with a long mask and gets
// the output marker only when its masks really pass the budget.
func TestStringWithEveryProbeCandidateFitsOrNotByItsMasks(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: strings.Repeat("M", 1000)})
	for name, value := range probeValues() {
		if got := r.SanitizeJSON(
			[]byte(`"` + strings.ReplaceAll(strings.ReplaceAll(value, `\`, ""), `"`, "") + `"`),
		); got == sanitizeJSONOverRender {
			t.Fatalf("%s: a string with no secret got the output marker", name)
		}
	}
}

// The probe must not be a byte of the value: 5,000 of one byte and 1,000
// copies of the six probe bytes of the first version hold no secret.
func TestLongMaskDoesNotChargeValueBytesAsMasks(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: strings.Repeat("M", 1000)})
	for _, value := range []string{
		strings.Repeat("~", 5000), strings.Repeat("~^|#@%", 1000), strings.Repeat("!", 5000),
	} {
		if got := r.SanitizeJSON([]byte(`"` + value + `"`)); got != value {
			t.Fatalf("%.12s: got %.60v", value, got)
		}
	}
}
