package redact

import (
	"strings"
	"testing"
)

func deepRecordInput() string {
	return strings.Repeat("[", maxScanDepth+1) + "\n\"{{canary:deep}}]\",\n" +
		strings.Repeat("]", maxScanDepth+1) + "\npublic tail\n"
}

const prefixedRecordInput = "INFO [worker] start {\n  \"Cookie\":\"{{canary:prefix}}\",\n" +
	"  \"note\":\"public context\"\n}\npublic tail\n"

func TestStreamMasksDepthLimitedRecord(t *testing.T) {
	t.Parallel()
	got := streamRuns(t, func() *chunkStream { return openStream(nil) }, deepRecordInput())
	if strings.Contains(got, "{{canary:deep}}") || !strings.HasSuffix(got, "\npublic tail\n") {
		t.Errorf("deep record leaked or lost tail: %s", clip(got))
	}
}

func TestStreamKeepsQuotedBracketsInsideDepthLimitedRecord(t *testing.T) {
	t.Parallel()
	const canary = "{{canary:quoted-depth}}"
	closing := strings.Repeat("]", maxScanDepth+1)
	for _, ending := range lineEndings {
		input := strings.Repeat("[", maxScanDepth+1) + ending +
			"'" + closing + "'," + ending + canary + ending + closing + ending +
			"public tail" + ending
		got := streamRuns(t, func() *chunkStream { return openStream(nil) }, input)
		if strings.Contains(got, canary) || !strings.HasSuffix(got, ending+"public tail"+ending) {
			t.Errorf("deep record leaked or lost tail: %s", clip(got))
		}
	}
}

func TestStreamHoldsMultilineRecord(t *testing.T) {
	t.Parallel()
	redactor := New(Options{})
	for _, ending := range lineEndings {
		stream := openStream(redactor)
		start := `{"note":` + ending
		if got := stream.RedactChunk(start); got != "" {
			t.Fatalf("unfinished record emitted %q", got)
		}
		end := `"public"}` + ending
		want := redactor.Redact(start + end)
		if got := stream.RedactChunk(end); got != want {
			t.Fatalf("completed record emitted %q, want %q", got, want)
		}
		assertAllStreamCuts(t, redactor, start+end, want)
	}
}

func TestStreamRecognizesPrefixedRecord(t *testing.T) {
	t.Parallel()
	got := streamOutput(openStream(New(Options{})), []string{prefixedRecordInput})
	if strings.Contains(got, "{{canary:prefix}}") ||
		!strings.Contains(got, "INFO [worker] start") || !strings.Contains(got, "public context") {
		t.Errorf("prefixed record leaked or lost context: %s", clip(got))
	}
}
