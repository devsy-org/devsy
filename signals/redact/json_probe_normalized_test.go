package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

// A string that is a JSON document comes out normalized, and the normal form
// may hold the characters a probe mask is made of. The probe must not take
// those for masks: this document has no registered value and fits whatever the
// mask length.
func TestProbeIgnoresNormalizedJSONBytes(t *testing.T) {
	t.Parallel()
	inner := `{"a":"\u0021","a":"\u0021"}`
	data, err := json.Marshal(inner)
	if err != nil {
		t.Fatal(err)
	}
	r := New(Options{Values: []string{"unrelated"}, Mask: strings.Repeat("M", 65537)})
	want := `{"a":"!"}`
	if got := r.SanitizeJSON(data); got != want {
		t.Fatalf("SanitizeJSON = %.60v, want %q", got, want)
	}
}
