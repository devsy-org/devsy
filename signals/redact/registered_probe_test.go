package redact

import (
	"fmt"
	"strings"
	"testing"
)

func registeredProbeValues() []string {
	var values []string
	for i := range len(probeChars) {
		b := string(probeChars[i])
		values = append(values, b, b+" ", b+" p")
	}
	return values
}

// A registered value that is a probe, or that a probe completes with the text
// beside it, must not make a string look cheap: the real mask is written once
// per match, so the output would grow with the mask. A value that matches the
// document ({"k": has a colon) is masked whole and is as cheap.
//
//nolint:paralleltest // allocation is counted per process
func TestRegisteredValuesNeverMatchTheProbe(t *testing.T) {
	inputs := [][]byte{
		[]byte(`{"k":"` + strings.Repeat("password=x ", 23000) + `"}`),
		[]byte(`{"k":"` + strings.Repeat(`\u0001password=x`, 15800) + `"}`),
	}
	limit := uint64(sanitizeJSONBytes)
	values := registeredProbeValues()
	if testing.Short() {
		values = values[:3]
	}
	for i, input := range inputs {
		if i == 1 {
			values = values[:0]
			for j := range len(probeChars) {
				values = append(values, string(probeChars[j]))
			}
		}
		checkRegisteredProbe(t, input, strideValues(values, raceValueStep), limit)
	}
}

// strideValues keeps every step-th value. In the list of three forms per
// character the sample still holds every form, because 8 is not a multiple
// of 3.
func strideValues(values []string, step int) []string {
	var kept []string
	for i := 0; i < len(values); i += step {
		kept = append(kept, values[i])
	}
	return kept
}

// registeredProbeMasks are the mask sizes of the sweep. Under the race
// detector the larger one is enough: it is the one at the limit.
func registeredProbeMasks() []int {
	if raceEnabled {
		return []int{65536}
	}
	return []int{60000, 65536}
}

func checkRegisteredProbe(t *testing.T, input []byte, values []string, limit uint64) {
	t.Helper()
	for _, mask := range registeredProbeMasks() {
		for _, value := range values {
			r := New(Options{Values: []string{value}, Mask: strings.Repeat("M", mask)})
			var got any
			allocated := allocatedBy(func() { got = r.SanitizeJSON(input) })
			if out := fmt.Sprint(got); allocated > limit || len(out) > sanitizeJSONRendered {
				t.Fatalf(
					"value %q mask %d: %d MiB allocated, output %.60q",
					value,
					mask,
					allocated>>20,
					got,
				)
			}
		}
	}
}

// The probe alphabet leaves out every byte of every pattern, in both cases.
func TestProbeAlphabetSkipsPatternBytes(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"aB!"}})
	for _, c := range []byte("aAbB!") {
		if strings.IndexByte(r.probeAlphabet(), c) >= 0 {
			t.Errorf("alphabet holds %q", c)
		}
	}
	if got := New(Options{}).probeAlphabet(); got != probeChars {
		t.Errorf("without values the alphabet is %q", got)
	}
}

// With every probe byte in a pattern there is no probe. A clean string is
// counted as it is, and one whose masks would pass the budget is withheld.
func TestNoProbeCountsTheOutput(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{probeChars}, Mask: strings.Repeat("M", 1000)})
	if absentProbe("x", r.probeAlphabet()) != "" {
		t.Fatal("a probe was found")
	}
	s := &jsonSanitizer{r: r, left: 1000}
	if !s.fits(strings.Repeat("a", 100)) {
		t.Error("a clean string is withheld")
	}
	s = &jsonSanitizer{r: r, left: 1000}
	if s.fits("password=zz password=zz") {
		t.Error("two masks of 1000 bytes fit in 1000")
	}
}
