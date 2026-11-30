package redact

import (
	"strings"
	"testing"
)

const (
	hiddenMask      = "HIDDEN"
	redactLabel     = "Redact"
	diagnosticLabel = "RedactDiagnostic"
)

func diagnosticStreamOutput(r *Redactor, input string, size int) string {
	stream := NewDiagnosticStream(r)
	var out strings.Builder
	for start := 0; start < len(input); start += size {
		out.WriteString(stream.RedactChunk(input[start:min(start+size, len(input))]))
	}
	return out.String() + stream.Flush()
}

func TestStreamClassifiesContinuationsWithTheConfiguredMask(t *testing.T) {
	r := New(Options{Mask: hiddenMask})
	for _, br := range []string{"\n", "\r\n", "\r"} {
		input := `note "Cookie": ***` + br + "    " + canary
		if got := r.RedactDiagnostic(input); strings.Contains(got, canary) {
			t.Fatalf("one shot %q gave %q", input, got)
		}
		for _, size := range []int{len(input), 7, 1} {
			if got := diagnosticStreamOutput(r, input, size); strings.Contains(got, canary) {
				t.Fatalf("stream %q in chunks of %d gave %q", input, size, got)
			}
		}
	}
	standalone := "HIDDEN\n    keep"
	if got := diagnosticStreamOutput(r, standalone, len(standalone)); got != standalone {
		t.Fatalf("a standalone mask changed: %q", got)
	}
}

func TestHeaderNameMustMatchWhole(t *testing.T) {
	r := New(Options{})
	for _, name := range []string{"Previous-X-Api-Key", "Old-Authorization", "X-Set-Cookie", "Not-Proxy-Authorization"} {
		input := name + ": available"
		if got := r.Redact(input); got != input {
			t.Errorf("Redact changed %q to %q", input, got)
		}
		if got := r.RedactDiagnostic(input); got != input {
			t.Errorf("RedactDiagnostic changed %q to %q", input, got)
		}
		if got := diagnosticStreamOutput(r, input, 1); got != input {
			t.Errorf("stream changed %q to %q", input, got)
		}
	}
	for _, input := range []string{
		"X-Api-Key: " + canary,
		"x-api-key=" + canary,
		"log line X-Api-Key: " + canary,
		"[Proxy-Authorization: Basic " + canary + "]",
		"Previous-X-Api-Key: available X-Api-Key: " + canary,
	} {
		if got := r.Redact(input); strings.Contains(got, canary) {
			t.Errorf("Redact %q gave %q", input, got)
		}
		if got := r.RedactDiagnostic(input); strings.Contains(got, canary) {
			t.Errorf("RedactDiagnostic %q gave %q", input, got)
		}
	}
}

func TestMaskedSingleQuotedMemberStaysStable(t *testing.T) {
	for _, mask := range []string{"", hiddenMask} {
		r := New(Options{Mask: mask})
		masked := r.Mask()
		input := `note {'Cookie':'` + masked + `', 'public':1}`
		if got := r.Redact(input); got != input {
			t.Errorf("mask %q: Redact changed %q to %q", mask, input, got)
		}
		if got := r.RedactDiagnostic(input); got != input {
			t.Errorf("mask %q: RedactDiagnostic changed %q to %q", mask, input, got)
		}
		more := `note {'Cookie':'` + masked + canary + `', 'public':1}`
		if got := r.Redact(
			more,
		); strings.Contains(got, canary) ||
			!strings.HasSuffix(got, "'public':1}") {
			t.Errorf("mask %q: %q gave %q", mask, more, got)
		}
	}
}

func TestRejectedMaskedMemberDoesNotUseUpTheFoldAttempt(t *testing.T) {
	value := "'Cookie':***, 'Cookie':bare\n  tail"
	matches := memberPattern.FindAllStringSubmatchIndex(value, -1)
	if len(matches) != 2 {
		t.Fatalf("found %d members, want 2", len(matches))
	}
	covered := coveredRun{lineStart: -2}
	covered.set(strings.IndexByte(value, '\n'))
	if end := covered.reach(value, defaultMask, matches[0]); end != covered.end {
		t.Fatalf("a masked member moved the run to %d", end)
	}
	if end := covered.reach(value, defaultMask, matches[1]); end != len(value) {
		t.Fatalf("the member after a masked one reached %d, want %d", end, len(value))
	}
}

func TestEscapedMemberFollowedByPublicTextMasksToTheLineEnd(t *testing.T) {
	r := New(Options{})
	input := `note {\"Cookie\":\"` + canary + `\", \"public\":1}`
	for name, got := range map[string]string{
		redactLabel: r.Redact(input), diagnosticLabel: r.RedactDiagnostic(input),
	} {
		if strings.Contains(got, canary) {
			t.Errorf("%s leaked: %q", name, got)
		}
	}
}
