package redact

import (
	"strings"
	"testing"
)

const overSizeMarker = "[value withheld: over 256 KiB sanitize limit]"

func TestSanitizeJSONOverSizeMarkerIsFixedAndDistinct(t *testing.T) {
	t.Parallel()
	secret := slogCanary(t, "{{canary:size-marker}}")
	input := []byte(`{"k":"` + secret + strings.Repeat("a", sanitizeJSONMax) + `"}`)
	redactors := map[string]*Redactor{
		"default":     New(Options{}),
		"custom":      New(Options{Mask: hiddenMask}),
		"with values": New(Options{Values: []string{secret, "aaaa", "sanitize", "withheld"}}),
		"no redactor": nil,
	}
	for name, r := range redactors {
		got := r.SanitizeJSON(input)
		if got != overSizeMarker {
			t.Fatalf("%s: got %.60v", name, got)
		}
		if r != nil && got == r.Mask() {
			t.Fatalf("%s: the marker equals the mask", name)
		}
		if strings.Contains(overSizeMarker, secret) {
			t.Fatalf("%s: the marker holds the input", name)
		}
	}
}

func TestSanitizeJSONInvalidKeepsTheMaskAndTooDeepHasItsMarker(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	deep := strings.Repeat("[", sanitizeJSONDepth+1) + strings.Repeat("]", sanitizeJSONDepth+1)
	if got := r.SanitizeJSON([]byte(`{"k":`)); got != r.Mask() {
		t.Errorf("invalid: got %.60v, want the mask", got)
	}
	if got := r.SanitizeJSON([]byte(deep)); got != sanitizeJSONOverDepth {
		t.Errorf("too deep: got %.60v, want the depth marker", got)
	}
}
