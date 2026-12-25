package redact

import (
	"strings"
	"testing"
)

// wrapString applies json.Marshal to s the given number of times, each
// result the next input.
func wrapString(t *testing.T, s string, times int) string {
	t.Helper()
	for range times {
		s = mustMarshalString(t, s)
	}
	return s
}

func TestSanitizeJSONAtTheMostRoundsTheLimitAllows(t *testing.T) {
	t.Parallel()
	// A credential cue needs four bytes, so one more round passes the limit.
	const seed = "auth=x"
	times := 0
	for len(wrapString(t, seed, times+1)) <= sanitizeJSONMax {
		times++
	}
	if times != 16 {
		t.Fatalf("the limit allows %d rounds of the seed, the test assumes 16", times)
	}
	for _, maskText := range []string{strings.Repeat("M", 64) + "<", strings.Repeat("M", 64)} {
		r := New(Options{Mask: maskText})
		got, _ := r.SanitizeJSON([]byte(wrapString(t, seed, times))).(string)
		want := wrapString(t, "auth="+maskText, times-1)
		if got != want {
			t.Errorf(
				"mask %d bytes: got %d bytes %.60q, want %d bytes",
				len(maskText),
				len(got),
				got,
				len(want),
			)
		}
	}
}
