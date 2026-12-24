package redact

import (
	"strings"
	"testing"
)

func TestStreamRestartsAfterStrayOpener(t *testing.T) {
	t.Parallel()
	stream := openStream(nil)
	const open = "{\n"
	if got := stream.RedactChunk(open); got != "" {
		t.Fatalf("first candidate emitted early: %q", got)
	}
	if got := stream.RedactChunk(open); got != open {
		t.Fatalf("expected only the stray opener, got %q", got)
	}
	const end = "\"note\": \"public\"\n}\n"
	if got := stream.RedactChunk(end) + stream.Flush(); got != open+end {
		t.Fatalf("second record lost: %q", got)
	}
	assertAllStreamCuts(t, nil, open+open+end, open+open+end)
}

func TestStreamStrayOpenerDoesNotConsumeLineBudget(t *testing.T) {
	t.Parallel()
	for _, ending := range lineEndings {
		prefix := "[" + ending
		line := strings.Repeat(" ", streamLineLimit-1) + "x"
		input := prefix + line + ending
		for _, cut := range []int{0, 1, len(prefix), len(prefix) + len(line) - 1, len(input)} {
			got := streamOutput(openStream(nil), []string{input[:cut], input[cut:]})
			if got != input {
				t.Fatalf("split %d changed a line at the limit: %s", cut, clip(got))
			}
		}
	}
}

func TestStreamMasksMalformedArrayAfterParsedElement(t *testing.T) {
	t.Parallel()
	for _, value := range []string{"123", "false", "{}", "[]"} {
		for _, ending := range lineEndings {
			prefix := "[" + ending + value + "," + ending
			input := prefix + "sample-value" + ending + keepTail + ending
			assertAllStreamCuts(t, nil, input, `"***"`+ending+keepTail+ending)
			assertAllStreamCuts(t, nil, prefix, `"***"`)
			assertAllStreamCuts(t, nil, "[INFO] public"+ending, "[INFO] public"+ending)
		}
	}
}

func TestStreamMasksInvalidEscapeInMultilineValue(t *testing.T) {
	t.Parallel()
	for _, ending := range lineEndings {
		input := "{" + ending + `  "note": "sample-value\:"` + ending + keepTail + ending
		assertAllStreamCuts(t, nil, input, `"***"`+ending+keepTail+ending)
	}
}

func TestStreamKeepsPhysicalLineMaskWhenGrouping(t *testing.T) {
	t.Parallel()
	const line = `  "https://sample-userinfo", "@example.invalid"`
	if got := New(Options{}).Redact(line); strings.Contains(got, "sample-userinfo") {
		t.Fatal("one-shot line no longer masks the test value")
	}
	for _, ending := range lineEndings {
		input := "[" + ending + line + ending + "]" + ending + keepTail + ending
		assertAllStreamCuts(t, nil, input, `"***"`+ending+keepTail+ending)
	}
}

func TestStreamBoundsMatchSpansInOpenRecord(t *testing.T) {
	t.Parallel()
	const lines = streamLineLimit + 5
	stream := openStream(New(Options{Values: []string{"\n"}}))
	if got := stream.RedactChunk("[" + strings.Repeat("\n", lines)); got != "" {
		t.Fatalf("open array emitted: %s", clip(got))
	}
	if got := len(stream.secrets); got > 2 {
		t.Fatalf("open array retained %d match spans, want at most 2", got)
	}
}
