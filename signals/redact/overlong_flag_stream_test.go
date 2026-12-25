package redact

import (
	"strings"
	"testing"
)

func TestDiagnosticMasksOverlongFlagRecords(t *testing.T) {
	t.Parallel()
	for name, input := range flagCueInputs() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			for _, chunks := range flagCutsEvery(input, 4) {
				checkDiagnosticChunks(t, chunks, overlongMask)
				checkDiagnosticChunks(t, append(chunks, "\r\noutside"), overlongMask+"\r\noutside")
			}
			checkOverlongFlagFlush(t, input)
		})
	}
}

func checkOverlongFlagFlush(t *testing.T, input string) {
	t.Helper()
	stream := diagnosticFixture(t)
	if got := streamOutput(stream, []string{input}); got != overlongMask {
		t.Fatalf("initial flush did not mask the whole record: %s", clip(got))
	}
	if got := streamOutput(stream, []string{"outside"}); got != "outside" {
		t.Fatalf("record after flush: %q", clip(got))
	}
}

func TestDiagnosticMemberCrossesInternalBatchBoundary(t *testing.T) {
	t.Parallel()
	const member = `"password"`
	const raw = `{"note":"public",` + member + `:"sample-value"}`
	const masked = `{"note":"public",` + member + `:"***"}`
	const batch = 16 << 10
	key := strings.Index(raw, member)
	tail := "\n" + strings.Repeat(strings.Repeat("x", streamLineLimit/3)+"\n", 3)
	for _, cut := range []int{key + 4, key + len(member), key + len(member) + 1, key + len(member) + 2} {
		prefix := strings.Repeat("p", batch-cut-1) + "\n"
		checkDiagnosticChunks(t, []string{prefix + raw + tail}, prefix+masked+tail)
	}
}
