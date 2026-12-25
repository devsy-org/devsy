package redact

import (
	"regexp"
	"strings"
	"testing"
)

// Regular expressions are the test oracle only; production code has none.
var tokenOracles = []*regexp.Regexp{
	regexp.MustCompile(`\bgh[pous]_[A-Za-z0-9]{36,255}`),
	regexp.MustCompile(`\bgithub_pat_\w{22,255}`),
	regexp.MustCompile(`\beyJ[\w-]{4,}\.eyJ[\w-]{4,}\.[\w-]*`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{16}\b`),
}

func oracleHasToken(text string) bool {
	for _, re := range tokenOracles {
		if re.MatchString(text) {
			return true
		}
	}
	return len(oraclePEMBlocks(text)) > 0 ||
		len(bearerSpans(text)) > 0 ||
		len(basicSpans(text)) > 0
}

func tokenFragments() []string {
	return []string{
		"ghp_",
		"gho_",
		"ghs_",
		"ghu_",
		"github_pat_",
		"eyJ",
		".",
		"-",
		"_",
		"=",
		" ",
		"\n",
		":",
		"\"",
		",",
		"AKIA",
		"ASIA",
		"-----BEGIN ",
		"-----END ",
		"----begin\t",
		"---- End  ",
		"private  key ----",
		"\t",
		"PRIVATE KEY-----",
		"PGP ",
		"PRIVATE KEY BLOCK-----",
		"PUBLIC KEY BLOCK-----",
		"RSA ",
		"RSA-PSS ",
		"ML-DSA-44 ",
		"-RSA ",
		"Bearer",
		"bearer",
		"Basic ",
		"basic",
		"Zm9v",
		"OmJhcg",
		strings.Repeat("a", 4),
		strings.Repeat("Q", 16),
		strings.Repeat("7", 22),
		strings.Repeat("b", 36),
		"x",
		"0",
		"A",
	}
}

func randomTokenText(rng *uint32) string {
	frags := tokenFragments()
	var out strings.Builder
	for range int(next(rng) % 14) {
		out.WriteString(frags[int(next(rng))%len(frags)])
	}
	return out.String()
}

func next(state *uint32) uint32 {
	*state = *state*1664525 + 1013904223
	return *state >> 8
}

func compareTokensToOracle(t *testing.T, text string) {
	t.Helper()
	if got, want := containsToken(text), oracleHasToken(text); got != want {
		t.Fatalf("containsToken(%q) = %v, oracle says %v", text, got, want)
	}
}

func TestTokenScannerMatchesOracle(t *testing.T) {
	t.Parallel()
	rng := uint32(7)
	for range 100000 {
		compareTokensToOracle(t, randomTokenText(&rng))
	}
}

func FuzzTokenScannerMatchesOracle(f *testing.F) {
	for _, seed := range []string{
		"ghp_" + strings.Repeat("a", 36), "eyJabcdefg.eyJabcdefg.", "bearer : :x", "basic Zm9vOmJhcg==",
		"-----BEGIN PRIVATE KEY-----", "-----BEGIN PGP PRIVATE KEY BLOCK-----\nx",
		"-----BEGIN RSA-PSS PRIVATE KEY-----\nx", "-----BEGIN -RSA PRIVATE KEY-----\nx",
		"AKIA" + strings.Repeat("A", 16), "eyJ-eyJabcdefg.eyJabcdefg.s",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if hasNonASCII(text) {
			return
		}
		compareTokensToOracle(t, text)
	})
}

// awsID is assembled at run time so the source holds no key-shaped literal.
func awsID(prefix string, tail int) string {
	return prefix + strings.Repeat("Q", tail)
}

func TestContainsTokenAWSAndEdges(t *testing.T) {
	t.Parallel()
	tests := map[string]struct {
		in   string
		want bool
	}{
		"akia id":              {"id " + awsID("AK"+"IA", 16) + " end", true},
		"asia session id":      {awsID("AS"+"IA", 16), true},
		"id too short":         {awsID("AK"+"IA", 15), false},
		"id too long":          {awsID("AK"+"IA", 17), false},
		"id inside a word":     {"x" + awsID("AK"+"IA", 16), false},
		"lower case id":        {strings.ToLower(awsID("AK"+"IA", 16)), false},
		"empty":                {"", false},
		"host name":            {"api.example.com:8443", false},
		"github token too big": {"ghp_" + strings.Repeat("a", 35), false},
		"pat minimum":          {"github_pat_" + strings.Repeat("a", 22), true},
		"pat too short":        {"github_pat_" + strings.Repeat("a", 21), false},
		"jwt after dash":       {"x-eyJabcdefg.eyJabcdefg.", true},
		"basic needs user:pw":  {"basic abcdefghij", false},
		"bearer needs value":   {"bearer ", false},
		"bearer is ascii only": {"bearer\u00a0x", false},
	}
	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			if got := containsToken(tc.in); got != tc.want {
				t.Errorf("containsToken(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}

func TestTokenSpansDoNotOverlapAndStayInRange(t *testing.T) {
	t.Parallel()
	rng := uint32(11)
	for range 20000 {
		text := randomTokenText(&rng)
		last := 0
		for _, span := range tokenSpans(text) {
			if span.start < last || span.end <= span.start || span.end > len(text) {
				t.Fatalf("bad span %v in %q", span, text)
			}
			last = span.end
		}
	}
}

func hasNonASCII(text string) bool {
	for i := range len(text) {
		if text[i] >= 0x80 {
			return true
		}
	}
	return false
}
