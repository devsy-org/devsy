package redact

import (
	"slices"
	"strings"
	"testing"
)

const keyPassword = "password"

var scanFragments = []string{
	"Authorization",
	"authorization",
	"Proxy-Authorization",
	"Cookie",
	"Set-Cookie",
	"cookie2",
	"X-Api-Key",
	"x-api-key",
	keyPassword,
	"Password",
	"passwd",
	"secret",
	"token",
	"api_key",
	"api-key",
	"apikey",
	"credential",
	"private_key",
	"access-key",
	"bearer",
	"Bearer",
	"basic",
	"Basic",
	"dvsy_",
	"sess_",
	"://",
	"http",
	"postgres",
	"ssh",
	"a1+.-",
	":",
	"=",
	" ",
	"  ",
	"\t",
	"\v",
	"\f",
	"\n",
	"\r",
	"\r\n",
	"\"",
	"'",
	"\\",
	"@",
	"/",
	"?",
	"#",
	"&",
	",",
	";",
	"{",
	"}",
	"[",
	"]",
	"abcdefgh",
	"Zm9vOmJhcg==",
	encodedLogin,
	"x",
	"12",
	"-",
	"-password",
	"--pwd",
	"_",
	"\u00e9",
	"\u00a0",
	"\u0085",
	"user:pw",
	"failed:",
	"cfg.",
	"2",
	"secret set",
	"Secret  Set",
	"--value",
	"--value=",
	"--pass",
	"--pwd",
	"--pwd=",
	"token",
	"Token ",
	"hunter2xyz",
	"NAME_1",
	"-token ",
	"-password ",
	"-pwd ",
	"-v ",
	"canary-aaaa1111",
	"2024-11-25T10:00:00Z",
}

// scanRand is a 32-bit linear congruential generator, enough to vary the
// fragments deterministically.
type scanRand uint32

func (s *scanRand) intn(n int) int {
	*s = *s*1664525 + 1013904223
	return int(*s>>8) % n
}

func randomScanText(rng *scanRand) string {
	var out strings.Builder
	for range 1 + rng.intn(24) {
		out.WriteString(scanFragments[rng.intn(len(scanFragments))])
	}
	return out.String()
}

func sortedSpans(spans []matchSpan) []matchSpan {
	slices.SortFunc(spans, func(a, b matchSpan) int {
		if a.start != b.start {
			return a.start - b.start
		}
		return a.end - b.end
	})
	return spans
}

func compareScanToRegex(t *testing.T, text string) {
	t.Helper()
	for _, flags := range []ruleFlags{{}, {folded: true}} {
		fast := sortedSpans(scanRuleSpans(text, flags))
		slow := sortedSpans(regexRuleSpans(text, flags))
		if !slices.Equal(fast, slow) {
			t.Fatalf("text %q flags %+v\nscan:  %v\nregex: %v", text, flags, fast, slow)
		}
	}
}

func TestScanMatchesRegexReference(t *testing.T) {
	t.Parallel()
	rng := scanRand(1)
	for range 60000 / raceScale {
		compareScanToRegex(t, randomScanText(&rng))
	}
}

func FuzzScanMatchesRegexReference(f *testing.F) {
	for _, seed := range []string{
		"password=\"a b\" tail", "Authorization:\r\n\tBearer x\r\n y", "postgres://u:p/a@h/x?y=a@b",
		"x-api-\u212aey={{canary:kelvin}} pa\u017fsword={{canary:long-s}}",
		"bearer : :x", "basic Zm9vOmJhcg== end", "dvsy_aaaaaaaa-b sess_12345678",
		"token \"canary-aaaa1111\" tail", "token 'canary-aaaa1111'", "token 2024-11-25T10:00:00Z ok",
		"token 12345678 token abc12345", "-password\vx tail", "Bearer\fT\vtail", "password=x\vtail",
		"Authorization:\vBasic\fZm9vOmJhcg==",
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		compareScanToRegex(t, text)
	})
}
