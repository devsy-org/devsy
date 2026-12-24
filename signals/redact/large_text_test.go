package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRedactLargeBoundaryKeepsOneShotRulesThroughLimit(t *testing.T) {
	t.Parallel()
	const suffix = `{"note":"public"}`
	input := strings.Repeat("x", maxOneShotBytes-len(suffix)) + suffix
	r := New(Options{})
	if got := r.Redact(input[:len(input)-1]); got != input[:len(input)-1] {
		t.Fatal("input below the limit changed")
	}
	if got := r.Redact(input); got != input {
		t.Fatal("input at the limit changed")
	}
	if got := r.Redact(input + "\n"); got != defaultMask {
		t.Fatal("input above the limit was not masked")
	}
}

func TestRedactLargePlainBatchesPreserveLateChanges(t *testing.T) {
	t.Parallel()
	var r *Redactor
	prefix := strings.Repeat("p", maxLargeLine) + "\r\n"
	prefix += strings.Repeat("ordinary line\n", maxOneShotBytes/14)
	const tail = "Bearer samplevalue\r\noutside"
	if got := r.Redact(prefix + tail); got != prefix+"Bearer ***\r\noutside" {
		t.Fatal("large plain input changed outside the masked value")
	}
	if got := r.Redact(prefix); got != prefix {
		t.Fatal("large plain input without credentials changed")
	}
}

func TestRedactLargeJSONScalarsAtOneShotLimit(t *testing.T) {
	t.Parallel()
	const limit = 1 << 20
	scalars := []any{
		"public", true, false, nil, 0, 123, -123, 0.25,
		json.Number("1e5"), json.Number("1E-5"), json.Number("1e+5"),
	}
	for _, value := range scalars {
		encoded, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		scalar := string(encoded)
		t.Run(scalar, func(t *testing.T) {
			t.Parallel()
			atLimit := strings.Repeat("\n", limit-len(scalar)) + scalar
			overLimit := "\t" + atLimit
			if !json.Valid([]byte(overLimit)) {
				t.Fatal("fixture is not a JSON scalar")
			}
			r := New(Options{})
			if got := r.Redact(atLimit); got != atLimit {
				t.Error("scalar at the bound changed")
			}
			if got := r.Redact(overLimit); got != r.Mask() {
				t.Error("scalar above the bound did not return one mask")
			}
		})
	}
}

func TestRedactLargePlainLookalikesAreNotJSON(t *testing.T) {
	t.Parallel()
	const limit = 1 << 20
	var r *Redactor
	for _, text := range []string{"01", "1e", "null false", "true north", "nullify"} {
		input := strings.Repeat("\n", limit) + text
		if got := r.Redact(input); got != input {
			t.Errorf("plain %q above the bound changed", text)
		}
	}
}

func TestRedactLargeUncertainInputFailsClosed(t *testing.T) {
	t.Parallel()
	plain := strings.Repeat("p\n", maxOneShotBytes/2+1)
	dense := strings.Repeat("Bearer x\n", maxOneShotBytes/9+1)
	tests := []struct {
		name  string
		input string
		r     *Redactor
	}{
		{"overlong line", strings.Repeat("p", maxLargeLine+1) + "\n" + plain, nil},
		{"JSON", plain + `{"note":"public"}`, nil},
		{"PEM", plain + pemBeginRSA + "\nexample body\n" + pemEndRSA, nil},
		{"registry", plain, New(Options{Values: []string{largeCanary}})},
		{"folded", plain, &Redactor{foldedHeaders: true}},
		{"long mask", plain, New(Options{Mask: strings.Repeat("m", maxLargeMask+1)})},
		{"output expansion", dense, New(Options{Mask: strings.Repeat("m", maxLargeMask)})},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.r.Redact(tc.input); got != tc.r.Mask() {
				t.Fatal("large input was not replaced with one mask")
			}
		})
	}
}
