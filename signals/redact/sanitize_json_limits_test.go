package redact

import (
	"strings"
	"testing"
)

const (
	limitCanaryKey   = "CANARYKEYq7"
	limitCanaryValue = "CANARYVALUEq7"
)

func limitMarkers() map[string]string {
	return map[string]string{
		"nodes":   sanitizeJSONOverNodes,
		"members": sanitizeJSONOverMembers,
		"depth":   sanitizeJSONOverDepth,
	}
}

func repeated(unit string, n int) string { return strings.Repeat(unit, n) }

// limitDocs holds a canary key and value in a document that trips one limit
// when over is true and sits exactly at the limit when it is false.
func limitDocs(over bool) map[string]string {
	extra := 0
	if over {
		extra = 1
	}
	head := `{"` + limitCanaryKey + `":"` + limitCanaryValue + `"`
	return map[string]string{
		// head is one member and the opening brace one value.
		"nodes":   head + `,"list":[` + repeated("1,", sanitizeJSONNodes-3+extra) + `1]}`,
		"members": head + repeated(`,"m":1`, sanitizeJSONMembers-1+extra) + `}`,
		"depth": head + `,"d":` + repeated("[", sanitizeJSONDepth-1+extra) +
			repeated("]", sanitizeJSONDepth-1+extra) + `}`,
	}
}

func limitRedactors() map[string]*Redactor {
	return map[string]*Redactor{
		"plain redactor":    New(Options{}),
		"custom mask":       New(Options{Mask: "[#]"}),
		"registered values": New(Options{Values: []string{limitCanaryValue, limitCanaryKey}}),
		"nil redactor":      nil,
	}
}

func TestSanitizeJSONNodeLimitHasItsOwnMarker(t *testing.T) {
	t.Parallel()
	checkLimitMarker(t, "nodes")
}

func TestSanitizeJSONMemberLimitHasItsOwnMarker(t *testing.T) {
	t.Parallel()
	checkLimitMarker(t, "members")
}

func TestSanitizeJSONDepthLimitHasItsOwnMarker(t *testing.T) {
	t.Parallel()
	checkLimitMarker(t, "depth")
}

func checkLimitMarker(t *testing.T, limit string) {
	t.Helper()
	want := limitMarkers()[limit]
	over, at := limitDocs(true)[limit], limitDocs(false)[limit]
	for name, r := range limitRedactors() {
		if got := r.SanitizeJSON([]byte(over)); got != want {
			t.Errorf("%s one over the %s limit: got %.80v, want %q", name, limit, got, want)
		}
		got := r.SanitizeJSON([]byte(at))
		if text, ok := got.(string); ok && strings.HasPrefix(text, "[value withheld") {
			t.Errorf("%s exactly at the %s limit: got the marker %v", name, limit, got)
		}
		if got == r.Mask() {
			t.Errorf("%s exactly at the %s limit: got the mask", name, limit)
		}
	}
}

func TestSanitizeJSONLimitMarkersHoldNothingOfTheInput(t *testing.T) {
	t.Parallel()
	for limit, input := range limitDocs(true) {
		for name, r := range limitRedactors() {
			got, ok := r.SanitizeJSON([]byte(input)).(string)
			if !ok || got != limitMarkers()[limit] {
				t.Fatalf("%s %s: result %.60v is not the constant", name, limit, got)
			}
			if strings.Contains(got, "CANARY") || strings.ContainsAny(got, "q7") {
				t.Errorf("%s %s: the marker holds a byte of the input", name, limit)
			}
		}
	}
}

func TestSanitizeJSONLimitMarkersAreDistinct(t *testing.T) {
	t.Parallel()
	seen := map[string]string{
		sanitizeJSONOverSize: "size", sanitizeJSONOverRender: "render",
	}
	for name, marker := range limitMarkers() {
		if other, dup := seen[marker]; dup {
			t.Errorf("%s marker equals the %s marker", name, other)
		}
		seen[marker] = name
		if !strings.HasPrefix(marker, "[value withheld: ") ||
			!strings.HasSuffix(marker, " sanitize limit]") {
			t.Errorf("%s marker %q is not in the style of the size marker", name, marker)
		}
		for mask, r := range limitRedactors() {
			if marker == r.Mask() {
				t.Errorf("%s marker equals the %s mask", name, mask)
			}
		}
	}
}

// A document over several limits gets one marker: the size check first, then
// the limit the scan crosses first, reading left to right; one byte that
// crosses both the depth and the value count is a depth.
func TestSanitizeJSONLimitOrderIsDeterministic(t *testing.T) {
	t.Parallel()
	nodes := repeated("1,", sanitizeJSONNodes)
	wide := "{" + repeated(`"a":1,`, sanitizeJSONMembers) + `"b":1}`
	cases := map[string]struct{ input, want string }{
		"size before depth": {
			repeated(
				"[",
				sanitizeJSONDepth+1,
			) + repeated(
				" ",
				sanitizeJSONMax,
			) + "]",
			sanitizeJSONOverSize,
		},
		"depth before nodes": {
			repeated("[", sanitizeJSONDepth+1) + nodes + "1]",
			sanitizeJSONOverDepth,
		},
		"nodes before depth": {
			"[" + nodes + repeated("[", sanitizeJSONDepth+1),
			sanitizeJSONOverNodes,
		},
		"members before nodes": {
			wide[:len(wide)-1] + `,"z":[` + nodes + "1]}",
			sanitizeJSONOverMembers,
		},
		"nodes before members": {"[" + nodes + wide + "]", sanitizeJSONOverNodes},
		"one byte, depth first": {
			repeated(
				"[",
				sanitizeJSONDepth,
			) + repeated(
				",",
				sanitizeJSONNodes-sanitizeJSONDepth,
			) + "[",
			sanitizeJSONOverDepth,
		},
		"invalid under the limits": {`{"a":`, ""},
	}
	r := New(Options{})
	for name, tc := range cases {
		want := any(tc.want)
		if tc.want == "" {
			want = r.Mask()
		}
		if got := r.SanitizeJSON([]byte(tc.input)); got != want {
			t.Errorf("%s: got %.70v, want %.70v", name, got, want)
		}
	}
}

// The scan reports the limit itself: an over-limit document costs the scan and
// nothing allocated. AllocsPerRun cannot run in a parallel test.
//
//nolint:paralleltest // testing.AllocsPerRun cannot run in a parallel test
func TestSanitizeJSONLimitMarkerPathDoesNotAllocate(t *testing.T) {
	r := New(Options{})
	for limit, input := range limitDocs(true) {
		data := []byte(input)
		if allocs := testing.AllocsPerRun(3, func() { r.SanitizeJSON(data) }); allocs > 1 {
			t.Errorf("%s: %v allocations per call, want a few bytes at most", limit, allocs)
		}
	}
}
