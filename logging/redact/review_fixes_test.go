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

func TestHyphenJoinedCredentialHeaderNamesStayMasked(t *testing.T) {
	r := New(Options{})
	for _, input := range []string{
		"Previous-X-Api-Key: " + canary,
		"--X-Api-Key: " + canary,
		"req-X-Api-Key: " + canary,
		"a-Authorization: Bearer " + canary,
		"X-Original-Authorization: Bearer " + canary,
		"xProxy-Authorization: Basic " + canary,
		"http_Set-Cookie: sid=" + canary,
		"user-Cookie: " + canary,
		"-Authorization=Bearer " + canary,
		"a-b-c-X-Auth-Token: " + canary,
		"x-X-Amz-Security-Token: " + canary,
		"foo -Authorization: Bearer " + canary,
		"Authorization: Bearer " + canary + "\n-Authorization: Bearer " + canary,
		"curl -H X-Api-Key: " + canary,
		"[Proxy-Authorization: Basic " + canary + "]",
	} {
		if got := r.Redact(input); strings.Contains(got, canary) {
			t.Errorf("Redact %q gave %q", input, got)
		}
		if got := r.RedactDiagnostic(input); strings.Contains(got, canary) {
			t.Errorf("RedactDiagnostic %q gave %q", input, got)
		}
		for _, size := range []int{len(input), 3, 1} {
			if got := diagnosticStreamOutput(r, input, size); strings.Contains(got, canary) {
				t.Errorf("stream %q in chunks of %d gave %q", input, size, got)
			}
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
	scan := fieldScan{text: value}
	first, second := strings.IndexByte(value, ':'), strings.LastIndexByte(value, ':')
	masked := scan.span(credentialBefore(value, first), first+1)
	bare := scan.span(credentialBefore(value, second), second+1)
	covered := coveredRun{lineStart: -2}
	covered.set(strings.IndexByte(value, '\n'))
	if end := covered.reach(value, defaultMask, &masked, maskFoldedField); end != covered.end {
		t.Fatalf("a masked member moved the run to %d", end)
	}
	if end := covered.reach(value, defaultMask, &bare, maskFoldedField); end != len(value) {
		t.Fatalf("the member after a masked one reached %d, want %d", end, len(value))
	}
}

func TestEscapedMemberFollowedByPublicTextMasksToTheLineEnd(t *testing.T) {
	r := New(Options{})
	input := `note {\"Cookie\":\"` + canary + `\", \"public\":1}`
	for name, got := range map[string]string{
		redactLabel: r.Redact(input), diagnosticLabel: r.RedactDiagnostic(input),
	} {
		if want := `note {\"Cookie\":***`; got != want {
			t.Errorf("%s gave %q, want %q", name, got, want)
		}
	}
}
