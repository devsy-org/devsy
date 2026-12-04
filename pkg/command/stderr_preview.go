package command

import (
	"errors"
	"os/exec"
	"strings"
	"unicode/utf8"

	"github.com/devsy-org/devsy/internal/diagnosticredact"
	"github.com/devsy-org/devsy/logging/redact"
)

const maxStderrProofBytes = 2 * maxCommandDiagnosticBytes

type stderrCapture struct {
	raw      boundedCapture
	original []byte
}

func (c *stderrCapture) Write(p []byte) (int, error) {
	c.keepOriginal(p)
	c.raw.append(p)
	return len(p), nil
}

func (c *stderrCapture) keepOriginal(p []byte) {
	if c.raw.omitted != 0 {
		if c.original != nil && len(p) <= maxStderrProofBytes-len(c.original) {
			c.original = append(c.original, p...)
		} else {
			c.original = nil
		}
		return
	}
	size := len(c.raw.prefix) + len(c.raw.tail)
	if len(p) <= maxCommandDiagnosticBytes-size || len(p) > maxStderrProofBytes-size {
		return
	}
	c.original = make([]byte, 0, maxStderrProofBytes)
	c.original = append(c.original, c.raw.prefix...)
	c.original = append(c.original, c.raw.tail...)
	c.original = append(c.original, p...)
}

func (e *Error) setCapturedDisplay(
	redactor *redact.Redactor,
	capture *stderrCapture,
	budget displayBudget,
) {
	raw := capture.raw.text()
	exit, exited := errors.AsType[*exec.ExitError](e.err)
	if exited {
		exit.Stderr = []byte(raw)
	}
	// A different component could continue an open field in stderr.
	if exited && e.err == exit && len(e.stdout) == 0 {
		if display, ok := capture.cleanDisplay(redactor, raw, exit.Error(), budget); ok {
			e.maskedOutput = &display
			return
		}
	}
	if capture.raw.omitted != 0 {
		e.setDisplay(redactor, commandStderr{omitted: true}, budget)
		return
	}
	e.setDisplay(redactor, captureCommandStderr(raw), budget)
}

func (c *stderrCapture) cleanDisplay(
	redactor *redact.Redactor,
	raw, status string,
	budget displayBudget,
) (string, bool) {
	if c.raw.omitted != 0 {
		return publicStderrDisplay(redactor, string(c.original), status, budget)
	}
	if len(raw)+len(status)+1 > int(budget) {
		return publicStderrDisplay(redactor, raw, status, budget)
	}
	return "", false
}

func publicStderrDisplay(
	redactor *redact.Redactor,
	original, status string,
	budget displayBudget,
) (string, bool) {
	if !completePlainStderr(original, redactor.Mask()) || !diagnosticredact.IsLabelFree(original) ||
		redactor.RedactRegistered(original) != original {
		return "", false
	}
	stream := diagnosticredact.Stream(redactor)
	masked := stream.RedactChunk(original) + stream.Flush()
	return formatStderrPreview(masked, status, int(budget))
}

func completePlainStderr(original, mask string) bool {
	if original == "" || !diagnosticLineEnd(rune(original[len(original)-1])) ||
		!utf8.ValidString(original) || strings.ContainsRune(original, '{') {
		return false
	}
	for line := range strings.FieldsFuncSeq(original, diagnosticLineEnd) {
		if !plainStderrLine(line, mask) {
			return false
		}
	}
	return true
}

func diagnosticLineEnd(r rune) bool {
	return r == '\r' || r == '\n'
}

func plainStderrLine(line, mask string) bool {
	if strings.HasPrefix(strings.TrimLeft(line, " \t"), "\"") {
		return false
	}
	for start := strings.IndexByte(line, '['); start >= 0; start = strings.IndexByte(line, '[') {
		line = line[start:]
		end := strings.IndexAny(line[1:], "[]") + 1
		if end == 0 || line[end] != ']' || possiblyStructuredStderrLine(line, mask) {
			return false
		}
		line = line[end+1:]
	}
	return true
}

func possiblyStructuredStderrLine(line, mask string) bool {
	prefix := diagnosticredact.StructuredRecordPrefix(line)
	return diagnosticredact.PossiblyStructuredRecord(prefix, mask) ||
		(len(prefix) < len(line) && diagnosticredact.PossiblyStructuredRecord(line, mask))
}

func formatStderrPreview(masked, status string, displayLimit int) (string, bool) {
	body := lineTerminated(masked)
	if len(body)+len(status) <= displayLimit {
		return body + status, true
	}
	var preview boundedCapture
	preview.append([]byte(masked))
	limit := displayLimit - len(status) - 1
	if limit <= stderrCaptureSize {
		return "", false
	}
	prefix := completeUTF8Prefix(preview.prefix)
	tail := preview.tail
	for {
		tail = skipPartialRune(tail)
		omitted := len(masked) - len(prefix) - len(tail)
		marker := omissionMarker(int64(omitted))
		extra := len(prefix) + len(marker) + len(tail) - limit
		if extra <= 0 {
			return string(prefix) + marker + string(tail) + "\n" + status, true
		}
		if extra > len(tail) {
			return "", false
		}
		tail = tail[extra:]
	}
}

func skipPartialRune(tail []byte) []byte {
	for len(tail) > 0 && !utf8.RuneStart(tail[0]) {
		tail = tail[1:]
	}
	return tail
}
