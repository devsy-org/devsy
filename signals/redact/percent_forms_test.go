package redact

import (
	"net/url"
	"strings"
	"testing"
)

const percentFixture = "<{{canary:percent}}>/"

func mixedPercentFixture() string {
	return strings.Replace(url.PathEscape(percentFixture), "%3C", "%3c", 1)
}

func TestMixedPercentEscapes(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{percentFixture}})
	mixed := mixedPercentFixture()
	if !r.ContainsValue(mixed) {
		t.Error("ContainsValue missed the mixed percent-escaped canary")
	}
	input := "public " + mixed + " tail"
	if got := r.Redact(input); strings.Contains(got, mixed) || !strings.Contains(got, "public ") ||
		!strings.HasSuffix(got, " tail") {
		t.Errorf("Redact leaked the mixed percent-escaped canary or lost context: %q", got)
	}
	assertAllStreamCuts(t, r, input, "public *** tail")
}

func TestPercentEscapesKeepOtherBytesCaseSensitive(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{percentFixture, "%A"}})
	if r.ContainsValue(strings.Replace(mixedPercentFixture(), "canary", "CANARY", 1)) {
		t.Error("folded a character outside a percent escape")
	}
	if !r.ContainsValue("%AB") || r.ContainsValue("%a-") {
		t.Error("changed exact matching of an incomplete escape")
	}
}

func TestPercentEscapeCaseMixes(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, value, form string
	}{
		{"inside one escape", "{{canary:ab}}\u00ab", "%7B%7Bcanary%3Aab%7D%7D%C2%AB"},
		{"across escapes", "<{{canary:cross}}>", "%3c%7B%7bcanary%3across%7D%7d%3E"},
		{"digits only", "\x01\x02\x03\x04", "%01%02%03%04"},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			r := New(Options{Values: []string{test.value}})
			forms := []string{
				test.form,
				mixCase(test.form, 0),
				mixCase(test.form, 1),
				strings.ToLower(test.form),
			}
			for _, form := range forms {
				if !r.ContainsValue(form) {
					t.Errorf("ContainsValue missed %q", form)
				}
				assertAllStreamCuts(t, r, "a "+form+" b", "a *** b")
			}
		})
	}
}

// mixCase flips the case of every other hex letter after a percent sign.
func mixCase(form string, parity int) string {
	out := []byte(form)
	count := 0
	for i := 0; i+2 < len(out); i++ {
		if out[i] != '%' {
			continue
		}
		for j := i + 1; j <= i+2; j++ {
			if upper := out[j] &^ 0x20; upper < 'A' || upper > 'F' {
				continue
			}
			if count%2 == parity {
				out[j] ^= 0x20
			}
			count++
		}
	}
	return string(out)
}

func TestPercentEscapeFoldingStopsAtEscapes(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"{{canary:fold}}"}})
	for _, form := range []string{"%7b%7bCANARY%3afold%7d%7d", "%7b%7bcanary%3aFOLD%7d%7d", "%7b%7bcanary%3Afold%7d%7"} {
		if r.ContainsValue(form) {
			t.Errorf("matched %q", form)
		}
	}
	if !r.ContainsValue("x%7b%7bcanary%3Afold%7D%7dx") {
		t.Error("missed the folded form inside text")
	}
}
