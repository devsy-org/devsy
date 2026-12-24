package redact

import (
	"strings"
	"testing"
)

const (
	testLiteralSecret  = "secret"
	testShortSecret    = "abc"
	testSelfOverlap    = "aba"
	testOverlapReverse = "bab"
	testCrossingSecret = "abc-secret-part"
	testCrossingTail   = "part-tail"
	testRepeatedSecret = "abcabc"
	testBearer         = "Bearer"
	testBearerValue    = "Bearer fresh-token"
	testOrdinary       = "ordinary"
	testProviderMask   = "[REDACTED]"
)

func testCredentialURL() string {
	return strings.Join([]string{"https://user", "pass@example.com"}, ":")
}

func TestRedactValuesAndOverlap(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, input, want string
		values            []string
	}{
		{"contained", "a secret b", "a *** b", []string{"sec", testLiteralSecret}},
		{
			"crossing",
			"safe abc-secret-part-tail visible",
			"safe [REDACTED] visible",
			[]string{testShortSecret, testCrossingSecret, testCrossingTail},
		},
		{"self overlap", "x ababa y", "x *** y", []string{testSelfOverlap}},
		{"repeated", "abcabcabcabc", defaultMask, []string{testRepeatedSecret}},
		{"binary", "a\x00\xffba\x00\xffb", defaultMask + defaultMask, []string{"a\x00\xffb"}},
		{testOrdinary, "ordinary output", "ordinary output", []string{"private"}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()
			mask := ""
			if test.name == "crossing" {
				mask = testProviderMask
			}
			r := New(Options{Values: test.values, Mask: mask})
			if got := r.Redact(test.input); got != test.want {
				t.Fatalf("Redact = %q, want %q", got, test.want)
			}
		})
	}
}

func TestEnvironmentAndExplicitPolicy(t *testing.T) {
	t.Parallel()
	opts := Options{
		Values: []string{testShortSecret, "whole-secret\nline-secret\nxyz"},
		Environment: []string{
			"PATH=/usr/local/bin", "API_TOKEN=canary-token", "COMMAND=secret-command", "AUTH=q",
		},
		Mask: testProviderMask,
	}
	r := New(opts)
	opts.Values[0] = testOrdinary
	opts.Environment[1] = "API_TOKEN=changed"
	input := "abc xyz whole-secret\nline-secret\nxyz /usr/local/bin canary-token secret-command q"
	want := "[REDACTED] xyz [REDACTED] /usr/local/bin [REDACTED] secret-command q"
	if got := r.Redact(input); got != want {
		t.Fatalf("Redact = %q, want %q", got, want)
	}
}

func TestEntriesAndCombine(t *testing.T) {
	t.Parallel()
	r := Combine(FromEntries([]string{"A=alpha=secret", "empty=", "invalid"}), nil,
		New(Options{Values: []string{"beta-secret"}, Mask: testProviderMask}))
	if got := r.Redact("alpha=secret beta-secret"); got != "*** ***" {
		t.Fatalf("combined Redact = %q", got)
	}
}

func TestFormatCredentialsAndNil(t *testing.T) {
	t.Parallel()
	var r *Redactor
	input := testCredentialURL() + "\nAuthorization: Bearer api-token, Basic"
	want := "https://***@example.com\nAuthorization: ***"
	if got := r.Redact(input); got != want {
		t.Fatalf("nil Redact = %q, want %q", got, want)
	}
	long := "https://" + strings.Repeat("x", 1024) + "@example.com"
	if got := r.Redact(long); got != "https://***@example.com" {
		t.Fatalf("long complete URL leaked: %q", got)
	}
}

func TestRedactFieldCredentialNames(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{testBearer}, Mask: testProviderMask})
	for _, key := range []string{
		"authorization", "PROXY-Authorization", "Cookie", "sEt-CookiE", "Cookie2", "Set-Cookie2",
	} {
		if got := r.RedactField(key, testBearerValue); got != testProviderMask {
			t.Fatalf("credential field %q: got %q", key, got)
		}
		if got := r.RedactField(key, ""); got != testProviderMask {
			t.Fatalf("empty credential field %q: got %q", key, got)
		}
	}
	if got := r.RedactField("X-Authorization", testBearerValue); got != testProviderMask {
		t.Fatalf("ordinary field did not mask its registered value: %q", got)
	}
}

//nolint:paralleltest // measures process-wide allocations
func TestMatcherLongSharedPrefixAndNoMatchAllocations(t *testing.T) {
	secret := strings.Repeat("a", 2048) + "b"
	r := New(Options{Values: []string{secret}})
	prefix := strings.Repeat("a", 8192) + "c "
	input := prefix + secret + " end"
	if got, want := r.Redact(input), prefix+"*** end"; got != want {
		t.Fatal("long shared-prefix redaction differed")
	}
	noMatch := strings.Repeat("a", 32768) + "c"
	if got := r.matchLengths(noMatch, len(noMatch)); got != nil {
		t.Fatal("no-match scan allocated a result")
	}
	if allocs := testing.AllocsPerRun(10, func() {
		_ = r.matchLengths(noMatch, len(noMatch))
	}); allocs != 0 {
		t.Fatalf("no-match matcher allocations = %v, want zero", allocs)
	}
	stream := openStream(r)
	split := len(input) - len(secret) + 1024
	got := stream.RedactChunk(input[:split]) + stream.RedactChunk(input[split:]) + stream.Flush()
	if got != prefix+"*** end" {
		t.Fatal("long shared-prefix stream differed")
	}
}

func BenchmarkRedactSharedPrefix(b *testing.B) {
	for _, size := range []struct {
		name string
		n    int
	}{
		{name: "4KiB", n: 4096},
		{name: "128KiB", n: 131072},
	} {
		b.Run(size.name, func(b *testing.B) {
			prefix := strings.Repeat("a", size.n)
			r := New(Options{Values: []string{prefix + "b"}})
			input := prefix + "c"
			b.SetBytes(int64(len(input)))
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				_ = r.Redact(input)
			}
		})
	}
}

func TestDefaultExplicitValuePolicy(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"a", "bc", "line-one\nline-two"}})
	tests := map[string]string{
		"one byte value":        "x a y",
		"two byte value":        "x bc y",
		"multi-line value":      "line-one\nline-two",
		"one line of the value": "line-one",
	}
	want := map[string]string{
		"one byte value":        maskedMiddle,
		"two byte value":        maskedMiddle,
		"multi-line value":      "***",
		"one line of the value": "line-one",
	}
	for name, input := range tests {
		if got := r.Redact(input); got != want[name] {
			t.Errorf("%s: Redact(%q) = %q, want %q", name, input, got, want[name])
		}
	}
}
