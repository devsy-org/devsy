package command

import (
	"fmt"
	"os/exec"
	"unicode/utf8"

	"github.com/devsy-org/devsy/logging/redact"
)

const stderrCaptureSize = 32 << 10

const (
	IncludeFailureStdout = true
	ExcludeFailureStdout = false
)

func Output(cmd *exec.Cmd, includeStdout bool) ([]byte, error) {
	return OutputWithErrorPrefix(cmd, includeStdout, "")
}

// OutputWithErrorPrefix reserves display space for the supplied failure prefix.
func OutputWithErrorPrefix(cmd *exec.Cmd, includeStdout bool, prefix string) ([]byte, error) {
	redactor := redact.New(redact.Options{Environment: cmd.Environ()})
	var capture *stderrCapture
	if cmd.Stderr == nil {
		capture = &stderrCapture{}
		cmd.Stderr = capture
	}
	stdout, err := cmd.Output()
	if err == nil {
		return stdout, nil
	}
	wrapped := &Error{err: err}
	if includeStdout {
		wrapped.stdout = stdout
	}
	prefix = boundedCommandPrefix(redactor, prefix, err)
	budget := displayBudget(maxCommandDiagnosticBytes - len(prefix))
	if capture != nil {
		wrapped.setCapturedDisplay(redactor, capture, budget)
	} else {
		wrapped.setDisplay(redactor, wrapped.displayStderr(), budget)
	}
	if prefix != "" {
		return stdout, fmt.Errorf("%s%w", prefix, wrapped)
	}
	return stdout, wrapped
}

func boundedCommandPrefix(redactor *redact.Redactor, prefix string, err error) string {
	if prefix == "" {
		return ""
	}
	room := maxCommandDiagnosticBytes - len(omittedCommandDiagnostic) - 1
	if len(prefix) > room-len(causeAfterOmission(redactor, err)) {
		return ""
	}
	return prefix
}

type boundedCapture struct {
	prefix  []byte
	tail    []byte
	omitted int64
}

func (c *boundedCapture) append(text []byte) {
	first := min(stderrCaptureSize-len(c.prefix), len(text))
	c.prefix = append(c.prefix, text[:first]...)
	text = text[first:]
	if len(text) >= stderrCaptureSize {
		c.omitted += int64(len(c.tail) + len(text) - stderrCaptureSize)
		c.tail = append(c.tail[:0], text[len(text)-stderrCaptureSize:]...)
		return
	}
	if excess := len(c.tail) + len(text) - stderrCaptureSize; excess > 0 {
		c.omitted += int64(excess)
		c.tail = c.tail[:copy(c.tail, c.tail[excess:])]
	}
	c.tail = append(c.tail, text...)
}

func (c *boundedCapture) text() string {
	return captureText(c.prefix, c.tail, c.omitted)
}

func completeUTF8Prefix(prefix []byte) []byte {
	start := len(prefix) - 1
	for start >= 0 && !utf8.RuneStart(prefix[start]) {
		start--
	}
	if start >= 0 && !utf8.FullRune(prefix[start:]) {
		return prefix[:start]
	}
	return prefix
}

func captureText(prefix, tail []byte, omitted int64) string {
	if omitted == 0 {
		return string(prefix) + string(tail)
	}
	return string(prefix) + omissionMarker(omitted) + string(tail)
}

func omissionMarker(omitted int64) string {
	return fmt.Sprintf("\n... omitting %d bytes ...\n", omitted)
}
