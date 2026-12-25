package redact

import (
	"slices"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// tokenLoop is the scanner driven one byte at a time, without scanTokens, so
// FindTokens is compared with the scanner and not with itself.
func tokenLoop(text string) []TokenMatch {
	scan := tokenScanner{text: text}
	var out []TokenMatch
	for i := 0; i < len(text); {
		span, next := scan.at(i)
		if span.end > span.start {
			out = append(out, TokenMatch{span.start, span.end})
		}
		i = max(next, i+1)
	}
	return out
}

// splitsCharacter reports a range that cuts a multi-byte character of valid
// text in two.
func splitsCharacter(text string, m TokenMatch) bool {
	if !utf8.ValidString(text) {
		return false
	}
	return !utf8.ValidString(text[m.Start:m.End]) ||
		m.Start > 0 && !utf8.RuneStart(text[m.Start]) ||
		m.End < len(text) && !utf8.RuneStart(text[m.End])
}

func checkFindTokens(t *testing.T, text string) {
	t.Helper()
	got := FindTokens(text)
	if want := tokenLoop(text); !slices.Equal(got, want) {
		t.Fatalf("FindTokens(%q) = %v, scanner gives %v", text, got, want)
	}
	last := 0
	for _, m := range got {
		if m.Start < last || m.End <= m.Start || m.End > len(text) {
			t.Fatalf("FindTokens(%q) has the bad range %v after %d", text, m, last)
		}
		last = m.End
		if splitsCharacter(text, m) {
			t.Fatalf("FindTokens(%q) splits a character with %v", text, m)
		}
	}
	checkBodiesCovered(t, text, got)
}

// oraclePEMBodies returns the byte range after each private key BEGIN marker,
// up to its END marker or the end of the text.
func oraclePEMBodies(text string) [][2]int {
	var bodies [][2]int
	for _, block := range oraclePEMBlocks(text) {
		begin, _ := oracleMarker(text, block.start, "begin", pemPrivateLabel)
		bodies = append(bodies, [2]int{begin.end, block.end})
	}
	return bodies
}

func checkBodiesCovered(t *testing.T, text string, found []TokenMatch) {
	t.Helper()
	covered := make([]bool, len(text))
	for _, m := range found {
		for i := m.Start; i < m.End; i++ {
			covered[i] = true
		}
	}
	for _, body := range oraclePEMBodies(text) {
		for i := body[0]; i < body[1]; i++ {
			if !covered[i] {
				t.Fatalf("FindTokens(%q) leaves byte %d of a key block body unmasked", text, i)
			}
		}
	}
}

func TestFindTokensAgreesWithTheScanner(t *testing.T) {
	t.Parallel()
	rng := uint32(23)
	for range 50000 {
		checkFindTokens(t, randomTokenText(&rng))
	}
	for _, text := range []string{
		"", "\u00e9ghp_" + strings.Repeat("a", 36) + "\u00e9",
		"caf\u00e9 " + awsID("AK"+"IA", 16) + " \u2028 tail",
		"-----BEGIN PRIVATE KEY-----\n\u00e9\u00e9",
	} {
		checkFindTokens(t, text)
	}
}

func TestFindTokensJWTShape(t *testing.T) {
	t.Parallel()
	const segment = "eyJabcdefg"
	for text, want := range map[string]string{
		segment + "." + segment + ".":           segment + "." + segment + ".",
		segment + "." + segment + ".sig-_":      segment + "." + segment + ".sig-_",
		"x " + segment + "." + segment + ".s y": segment + "." + segment + ".s",
		segment + ".abcdefgh.":                  "",
		segment + "." + segment:                 "",
		"eyJabc." + segment + ".":               "",
		segment + ".eyJabc.":                    "",
		"a" + segment + "." + segment + ".":     "",
	} {
		got := ""
		if found := FindTokens(text); len(found) > 0 {
			got = text[found[0].Start:found[0].End]
		}
		if got != want {
			t.Errorf("%q: matched %q, want %q", text, got, want)
		}
	}
}

func FuzzFindTokens(f *testing.F) {
	for _, seed := range []string{
		"ghp_" + strings.Repeat("a", 36), "eyJabcdefg.eyJabcdefg.", "x\u00e9eyJabcdefg.eyJabcdefg.s\u00e9",
		"-----BEGIN PRIVATE KEY-----\n\u00e9", "ASIA" + strings.Repeat("Q", 16) + "\xff",
		"github_pat_" + strings.Repeat("a", 22),
	} {
		f.Add(seed)
	}
	const keyBlock = pemBeginRSA + "\n" + pemBodyOne + "\n" + pemDashes + "END RSA PRIVATE KEY" + pemDashes
	for _, seed := range []string{
		"eyJabcdefg.eyJabcdefg.sig" + keyBlock, "eyJabcdefg.eyJabcdefg." + keyBlock,
		"ghp_" + strings.Repeat("a", 36) + keyBlock,
		"github_pat_" + strings.Repeat("a", 22) + keyBlock,
		awsID("AK"+"IA", 16) + keyBlock,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		checkFindTokens(t, text)
	})
}

// FindTokens only wraps the scanner: it allocates the result slice and
// nothing else.
//
//nolint:paralleltest // allocation counts are per process
func TestFindTokensAllocatesNoMoreThanTheScanner(t *testing.T) {
	text := strings.Repeat("log ghp_"+strings.Repeat("a", 36)+" "+awsID("AK"+"IA", 16)+" ", 50)
	find := testing.AllocsPerRun(20, func() { _ = FindTokens(text) })
	scan := testing.AllocsPerRun(20, func() { _ = scanTokens(text) })
	if find > scan {
		t.Fatalf("FindTokens allocates %.0f times, the scanner %.0f", find, scan)
	}
	if none := testing.AllocsPerRun(20, func() { _ = FindTokens("plain log line") }); none != 0 {
		t.Fatalf("FindTokens allocates %.0f times for text with no token", none)
	}
}

func TestFindTokensIsSafeForConcurrentUse(t *testing.T) {
	t.Parallel()
	text := "a ghp_" + strings.Repeat("a", 36) + " eyJabcdefg.eyJabcdefg.s " + awsID("AS"+"IA", 16)
	want := FindTokens(text)
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			for range 200 {
				if got := FindTokens(text); !slices.Equal(got, want) {
					t.Errorf("concurrent FindTokens gave %v, want %v", got, want)
					return
				}
			}
		})
	}
	wg.Wait()
}
