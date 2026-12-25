package redact

import (
	"strings"
	"testing"
)

// oracleLengths is the longest registered form starting at each byte of text,
// found by comparing every position with every pattern. A pattern matches
// exactly. A percent-encoded form also matches with its escape hex digits in
// either case when it starts where the text is not inside an escape.
func oracleLengths(patterns []string, folded foldedSet, text string) []int {
	inside := escapeDigitPositions(text)
	lengths := make([]int, len(text))
	for start := range text {
		for _, pattern := range patterns {
			if len(pattern) <= lengths[start] || start+len(pattern) > len(text) {
				continue
			}
			candidate := text[start : start+len(pattern)]
			if candidate == pattern ||
				oracleFoldedMatch(pattern, folded, candidate, inside[start]) {
				lengths[start] = len(pattern)
			}
		}
	}
	return lengths
}

func oracleFoldedMatch(pattern string, folded foldedSet, candidate string, insideEscape bool) bool {
	if _, ok := folded[pattern]; !ok || insideEscape {
		return false
	}
	digits := escapeDigitPositions(pattern)
	for i := range len(pattern) {
		sameFold := digits[i] && strings.EqualFold(pattern[i:i+1], candidate[i:i+1])
		if pattern[i] != candidate[i] && !sameFold {
			return false
		}
	}
	return true
}

// escapeDigitPositions marks the two hex digits of every %HH escape, reading
// left to right.
func escapeDigitPositions(text string) []bool {
	marks := make([]bool, len(text)+1)
	for i := 0; i+2 < len(text); {
		if text[i] == '%' && isHexDigit(text[i+1]) && isHexDigit(text[i+2]) {
			marks[i+1], marks[i+2] = true, true
			i += 3
			continue
		}
		i++
	}
	return marks
}

var (
	oracleValueParts = []string{"/", "%", "a", "f", "F", "Q", "2", "\n", "B", "G", "{"}
	oracleTextParts  = []string{
		escSlashLower,
		escSlashUpper,
		"%0a",
		"%0A",
		"%25",
		"%7b",
		escBrace,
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
	}
)

// sequence is a linear congruential generator, so the cases are the same on
// every run.
type sequence int

func (s *sequence) below(limit int) int {
	*s = (*s*1103515245 + 12345) & 0x7fffffff
	return int(*s>>8) % limit
}

func randomJoin(rng *sequence, parts []string, minimum, spread int) string {
	var out strings.Builder
	for range minimum + rng.below(spread) {
		out.WriteString(parts[rng.below(len(parts))])
	}
	return out.String()
}

func TestMatcherAgreesWithTheNaiveOracle(t *testing.T) {
	t.Parallel()
	rng := sequence(12345)
	rng.below(1)
	for round := range 4000 {
		values := []string{
			randomJoin(&rng, oracleValueParts, 1, 4),
			randomJoin(&rng, oracleValueParts, 1, 4),
		}
		r := New(Options{Values: values})
		text := randomJoin(&rng, oracleTextParts, 1, 10)
		patterns, folded := foldedPatternSet(r.values)
		want := oracleLengths(patterns, folded, text)
		got := r.matchLengths(text, len(text))
		for start, length := range want {
			if start >= len(got) && length == 0 {
				continue
			}
			if start >= len(got) || got[start] != length {
				t.Fatalf(
					"round %d values %q text %q: length at %d is %v, want %v",
					round,
					values,
					text,
					start,
					got,
					want,
				)
			}
		}
		if contains := r.ContainsValue(text); contains != anyPositive(want) {
			t.Fatalf(
				"round %d values %q text %q: ContainsValue %v, oracle %v",
				round,
				values,
				text,
				contains,
				want,
			)
		}
	}
}

func anyPositive(values []int) bool {
	for _, value := range values {
		if value > 0 {
			return true
		}
	}
	return false
}
