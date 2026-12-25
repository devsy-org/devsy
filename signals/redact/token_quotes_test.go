package redact

import (
	"strings"
	"testing"
)

func TestTokenQuoteWindowReusesBoundsAndRechecksShape(t *testing.T) {
	t.Parallel()
	text := `"2026-01-01 example \" ordinary123"`
	start := strings.IndexByte(text, '\\') + 1
	var window tokenQuoteWindow
	outer, outerMatch := window.valueAt(text, 0)
	firstWork := window.scanned
	suffix, suffixMatch := window.valueAt(text, start)
	if outerMatch || !suffixMatch || suffix.end != outer.end || suffix.start != start+1 {
		t.Fatalf("unexpected quote window decisions: outer=%v, suffix=%v", outerMatch, suffixMatch)
	}
	if window.scanned != firstWork {
		t.Fatalf("rescanned the cached quote window: work %d became %d", firstWork, window.scanned)
	}
}

func TestTokenQuoteWindowScansEachBodyByteAtMostOnce(t *testing.T) {
	t.Parallel()
	text := strings.Repeat(`"plain \" example \" example123"`+"\n", 256)
	var window tokenQuoteWindow
	for i := range len(text) {
		if text[i] == '"' {
			_, _ = window.valueAt(text, i)
		}
	}
	if window.scanned == 0 || window.scanned > len(text) {
		t.Fatalf("scanned %d body bytes for %d input bytes", window.scanned, len(text))
	}
}
