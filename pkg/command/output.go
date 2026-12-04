package command

import (
	"errors"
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
	redactor := redact.New(redact.Options{Environment: cmd.Environ()})
	var capture *boundedCapture
	if cmd.Stderr == nil {
		capture = &boundedCapture{}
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
	var stderr commandStderr
	if capture != nil {
		stderr = capture.finish(err, redactor)
	} else {
		stderr = wrapped.displayStderr(redactor)
	}
	wrapped.setDisplay(redactor, stderr)
	return stdout, wrapped
}

type boundedCapture struct {
	prefix  []byte
	tail    []byte
	omitted int64
}

func (c *boundedCapture) Write(p []byte) (int, error) {
	c.append(p)
	return len(p), nil
}

func (c *boundedCapture) finish(cause error, redactor *redact.Redactor) commandStderr {
	raw := c.text()
	if exit, ok := errors.AsType[*exec.ExitError](cause); ok {
		exit.Stderr = []byte(raw)
	}
	if c.omitted != 0 {
		return commandStderr{omitted: true}
	}
	return maskCommandStderr(redactor, raw)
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
	return fmt.Sprintf("%s\n... omitting %d bytes ...\n%s", prefix, omitted, tail)
}
