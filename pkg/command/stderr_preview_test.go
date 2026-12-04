package command

import (
	"os/exec"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/devsy-org/devsy/internal/diagnosticredact"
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

func TestOutputWithInspectPrefixBoundsEveryCaptureShape(t *testing.T) {
	const prefix = "inspect image: "
	const status = "exit status 3"
	const line = "\u00E9\n"
	const record = "{\"status\":\"ok\"}\n"
	padding := strings.Repeat(line, (maxCommandDiagnosticBytes-len(status)-8)/len(line))
	middle := (len(padding) / (2 * len(line))) * len(line)
	short := len(padding) - ((len(record) + len(line) - 1) / len(line) * len(line))
	for _, tc := range []struct {
		name, stdout, stderr string
	}{
		{"stderr only", "", record + padding[:short]},
		{"clean stderr preview", "", padding + strings.Repeat(line, 128) + "public tail\n"},
		{"failure stdout", padding, ""},
		{"mixed", padding[:middle], padding[middle:]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cmd := foldedChild(t, tc.stdout, tc.stderr)
			_, err := OutputWithErrorPrefix(cmd, IncludeFailureStdout, prefix)
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit)
			assert.Equal(t, 3, exit.ExitCode())
			display := err.Error()
			assert.True(t, strings.HasPrefix(display, prefix))
			assert.True(t, strings.HasSuffix(display, status))
			assert.True(t, utf8.ValidString(display))
			assert.LessOrEqual(t, len(display), maxCommandDiagnosticBytes)
			t.Logf("display bytes: %d", len(display))
		})
	}
}

func TestOutputOmitsMaskLedStderrPreview(t *testing.T) {
	const remainder = "public mask-led detail"
	stderr := "[***, " + remainder + "]\n" + strings.Repeat("a\n", maxCommandDiagnosticBytes/2)
	cmd := foldedChild(t, "", stderr)
	_, err := OutputWithErrorPrefix(cmd, IncludeFailureStdout, "inspect image: ")
	var exit *exec.ExitError
	require.ErrorAs(t, err, &exit)
	assert.Equal(t, 3, exit.ExitCode())
	display := err.Error()
	assert.True(t, strings.Contains(display, omittedCommandDiagnostic), "expected opaque omission")
	assert.False(
		t,
		strings.Contains(display, remainder),
		"unexpected preview of mask-led container",
	)
}

func TestOutputOmitsWideStructuredStderrPreview(t *testing.T) {
	const window = 64 << 10
	const remainder = "public wide detail"
	for _, tc := range []struct {
		name, line     string
		clipped, whole bool
	}{
		{"clipped only", "[1" + strings.Repeat(" ", window-2) + remainder + "]", true, false},
		{"whole line only", "[" + strings.Repeat("a", window-1) + "***, " + remainder + "]", false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(
				t,
				tc.clipped,
				diagnosticredact.PossiblyStructuredRecord(tc.line[:window], "***"),
			)
			require.Equal(t, tc.whole, diagnosticredact.PossiblyStructuredRecord(tc.line, "***"))

			cmd := foldedChild(t, "", tc.line+"\n")
			_, err := OutputWithErrorPrefix(cmd, IncludeFailureStdout, "inspect image: ")
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit)
			assert.Equal(t, 3, exit.ExitCode())
			display := err.Error()
			assert.True(
				t,
				strings.Contains(display, omittedCommandDiagnostic),
				"expected opaque omission",
			)
			assert.False(
				t,
				strings.Contains(display, remainder),
				"unexpected preview of wide record",
			)
		})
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
