package redact

import (
	"slices"
	"testing"
)

const (
	escSlashLower = "%2f"
	escSlashUpper = "%2F"
	escBrace      = "%7B"
)

var (
	diffValueParts = []string{
		"/",
		"%",
		"a",
		"f",
		"F",
		"A",
		"Q",
		"2",
		"0",
		"\n",
		"B",
		"G",
		"{",
		" ",
		"=",
		"\xff",
		escSlashLower,
		escSlashUpper,
		escBrace,
		"\u00e9",
		tokenWord,
		keyPassword,
		"//",
		"///",
		"/ /",
		"{/",
	}
	diffTextParts = []string{
		escSlashLower,
		escSlashUpper,
		"%0a",
		"%0A",
		"%25",
		"%7b",
		escBrace,
		"%7",
		"f",
		"F",
		"Q",
		"a",
		"2",
		"/",
		"\n",
		"%",
		"B",
		"%2",
		"{",
		" ",
		"=",
		"\xff",
		"\u00e9",
		tokenWord,
		keyPassword,
		"%C3%A9",
		"%c3%a9",
		"Zg==",
		"YQ",
		"x",
		"%2f%2f",
		"%2F%2f%2F",
		"%2f%2F%2f%2F",
	}
)

// scanTrace is what a forward scan reports after every byte.
func scanTrace(text string, advance func(byte) (int, int)) [][2]int {
	trace := make([][2]int, len(text))
	for i := range len(text) {
		longest, proper := advance(text[i])
		trace[i] = [2]int{longest, proper}
	}
	return trace
}

// The compact matcher must agree with the pointer matcher it replaced on every
// registration and text: the longest form starting at each byte, and the
// longest and proper lengths after each byte of a forward scan.
func TestCompactMatcherAgreesWithThePointerMatcher(t *testing.T) {
	t.Parallel()
	rng := sequence(777)
	rng.below(1)
	for round := range 6000 {
		values := make([]string, 1+rng.below(4))
		for i := range values {
			values[i] = randomJoin(&rng, diffValueParts, 1, 6)
		}
		compareMatchers(
			t,
			round,
			diffCase{values, randomJoin(&rng, diffTextParts, 1, 14), rng.below(1 << 20)},
		)
	}
}

// Many values that start with different bytes give nodes more than eight edges,
// which are searched by key.
func TestCompactMatcherAgreesWithWideFanOut(t *testing.T) {
	t.Parallel()
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789%/ \n"
	letters := make([]string, len(alphabet))
	for i := range len(alphabet) {
		letters[i] = alphabet[i : i+1]
	}
	rng := sequence(4242)
	rng.below(1)
	for round := range 600 {
		values := make([]string, 20+rng.below(40))
		for i := range values {
			values[i] = randomJoin(&rng, letters, 2, 5)
		}
		compareMatchers(
			t,
			round,
			diffCase{values, randomJoin(&rng, letters, 20, 40), rng.below(1 << 20)},
		)
	}
}

type diffCase struct {
	values []string
	text   string
	seed   int
}

func compareMatchers(t *testing.T, round int, c diffCase) {
	t.Helper()
	values, text, seed := c.values, c.text, c.seed
	patterns, folded := foldedPatternSet(values)
	compact := newByteMatcher(patterns, folded)
	legacy := newLegacyMatcher(patterns, folded)
	cut := seed % (len(text) + 1)
	if got, want := matchLengthsWith(
		compact,
		text,
		cut,
	), legacyLengths(
		legacy,
		text,
		cut,
	); !sameLengths(
		got,
		want,
	) {
		t.Fatalf(
			"round %d values %q text %q cut %d: lengths %v, want %v",
			round,
			values,
			text,
			cut,
			got,
			want,
		)
	}
	scan, old := compact.start(), legacy.start()
	got := scanTrace(text, func(b byte) (int, int) {
		scan = compact.advance(scan, b)
		return scan.longest(), scan.proper()
	})
	want := scanTrace(text, func(b byte) (int, int) {
		old = legacy.advance(old, b)
		return old.longest(), old.proper()
	})
	if !slices.Equal(got, want) {
		t.Fatalf("round %d values %q text %q: scan %v, want %v", round, values, text, got, want)
	}
}

func sameLengths(a, b []int) bool {
	for i := range max(len(a), len(b)) {
		var x, y int
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			return false
		}
	}
	return true
}
