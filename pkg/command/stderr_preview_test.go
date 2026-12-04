package command

import (
	"os/exec"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/devsy-org/devsy/logging/redact"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestStderrPreviewKeepsCompletePublicOutput(t *testing.T) {
	const status = "exit status 3"
	const tail = "public tail\n"
	original := strings.Repeat("a\n", (maxStderrProofBytes-len(tail))/2) + tail
	for _, size := range []int{maxCommandDiagnosticBytes, maxStderrProofBytes} {
		for _, chunk := range []int{8191, stderrCaptureSize} {
			raw := original[:size-len(tail)] + tail
			capture := writeStderrCapture(t, raw, chunk)
			display, ok := capture.cleanDisplay(
				redact.FromEntries(nil), capture.raw.text(), status, maxCommandDiagnosticBytes,
			)
			require.True(t, ok)
			assert.Contains(t, display, "omitting ")
			assert.Contains(t, display, tail)
			assert.True(t, utf8.ValidString(display))
			assert.LessOrEqual(t, len(display), maxCommandDiagnosticBytes)
			assert.True(t, strings.HasSuffix(display, status))
		}
	}
}

func TestStderrPreviewWithholdsUnprovenOutput(t *testing.T) {
	const fixture = "synthetic-registered-stderr"
	padding := strings.Repeat("a\n", maxCommandDiagnosticBytes/2)
	redactor := redact.New(redact.Options{Values: []string{fixture}})
	for _, raw := range []string{
		padding + "incomplete final line",
		padding + "public prefix {\"status\":\"incomplete\n",
		"Cookie: synthetic-labeled-stderr\n" + padding,
		padding + fixture + "\n",
		strings.Repeat("a\n", maxStderrProofBytes/2+1),
	} {
		capture := writeStderrCapture(t, raw, 8191)
		wrapped := &Error{err: &exec.ExitError{}}
		wrapped.setCapturedDisplay(redactor, capture, maxCommandDiagnosticBytes)
		assert.Contains(t, wrapped.Error(), omittedCommandDiagnostic)
		assert.NotContains(t, wrapped.Error(), fixture)
	}
}

func writeStderrCapture(t *testing.T, raw string, size int) *stderrCapture {
	t.Helper()
	capture := &stderrCapture{}
	for offset := 0; offset < len(raw); offset += size {
		part := raw[offset:min(len(raw), offset+size)]
		n, err := capture.Write([]byte(part))
		require.NoError(t, err)
		require.Equal(t, len(part), n)
	}
	return capture
}
