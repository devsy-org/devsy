package command

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/diagnosticredact"
	"github.com/devsy-org/devsy/logging/redact"
)

func WrapCommandError(stdout []byte, err error) error {
	if err == nil {
		return nil
	}

	return &Error{
		stdout: stdout,
		err:    err,
	}
}

func WrapCommandErrorWithEnvironment(stdout []byte, err error, environment []string) error {
	if err == nil {
		return nil
	}
	wrapped := &Error{stdout: stdout, err: err}
	redactor := redact.New(redact.Options{Environment: environment})
	wrapped.setDisplay(redactor, wrapped.displayStderr())
	return wrapped
}

func WrapCombinedOutputError(output string, err error, environment []string) error {
	if err == nil {
		return nil
	}
	redactor := redact.New(redact.Options{Environment: environment})
	if len(output) > maxCommandDiagnosticBytes {
		return wrapOmittedCombinedOutput(output, redactor, err)
	}
	rawCause := err.Error()
	trimmed := strings.TrimSpace(output)
	display, fits := maskedCombinedDisplay(redactor, trimmed, rawCause)
	if !fits {
		return wrapOmittedCombinedOutput(output, redactor, err)
	}
	if trimmed == "" && display == rawCause {
		return err
	}
	if trimmed == "" {
		output = ""
	}
	return combinedError(output, display, err)
}

func maskedCombinedDisplay(redactor *redact.Redactor, output, cause string) (string, bool) {
	raw, fits := boundedDisplay(lineTerminated(output), cause)
	if !fits {
		return "", false
	}
	display := diagnosticredact.Record(redactor, raw)
	if output != "" {
		formatted := formatCombinedSeparator(display, output, cause)
		if len(formatted) > maxCommandDiagnosticBytes {
			return "", false
		}
		if formatted != display {
			display = diagnosticredact.Record(redactor, formatted)
		}
	}
	return boundedDisplay(display)
}

func formatCombinedSeparator(display, output, cause string) string {
	if tail, ok := strings.CutPrefix(display, output+"\n"); ok {
		return output + ": " + tail
	}
	if head, ok := strings.CutSuffix(display, "\n"+cause); ok {
		return head + ": " + cause
	}
	return display
}

func wrapOmittedCombinedOutput(output string, redactor *redact.Redactor, err error) *Error {
	var prefix string
	if len(output) <= maxCommandDiagnosticBytes {
		prefix = completeOutputBeforeOmission(redactor, output)
	}
	cause := causeAfterOmission(redactor, err)
	display, fits := boundedDisplay(
		lineTerminated(prefix), omittedCommandDiagnostic, ": ", cause,
	)
	if !fits {
		display, _ = boundedDisplay(omittedCommandDiagnostic, ": ", cause)
	}
	return combinedError(output, display, err)
}

func combinedError(output, display string, err error) *Error {
	return &Error{captured: output, maskedOutput: &display, err: err}
}

type Error struct {
	stdout       []byte
	captured     string
	maskedOutput *string
	err          error
}

func (e *Error) Error() string {
	if e.maskedOutput != nil {
		return *e.maskedOutput
	}
	redactor := redact.New(redact.Options{Environment: os.Environ()})
	return e.display(redactor, e.displayStderr())
}

func (e *Error) Unwrap() error {
	return e.err
}

func MatchErrorOutput(err error, match func(string) bool) bool {
	return err != nil && (match(err.Error()) || matchOriginalCommandOutput(err, match))
}

func matchOriginalCommandOutput(err error, match func(string) bool) bool {
	switch err := err.(type) {
	case nil:
		return false
	case *Error:
		return match(err.output()) || matchOriginalCommandOutput(err.err, match)
	case interface{ Unwrap() []error }:
		return slices.ContainsFunc(err.Unwrap(), func(cause error) bool {
			return matchOriginalCommandOutput(cause, match)
		})
	default:
		return matchOriginalCommandOutput(errors.Unwrap(err), match)
	}
}

func (e *Error) output() string {
	if e.captured != "" {
		return e.captured + ": " + e.err.Error()
	}
	return commandErrorOutput(string(e.stdout), e.stderr(), e.err.Error())
}

func (e *Error) stderr() string {
	return string(e.stderrBytes())
}

func (e *Error) stderrBytes() []byte {
	if exit, ok := errors.AsType[*exec.ExitError](e.err); ok {
		return exit.Stderr
	}
	return nil
}

type commandStderr struct {
	text    string
	omitted bool
}

func (e *Error) displayStderr() commandStderr {
	return captureCommandStderr(e.stderrBytes())
}

func captureCommandStderr[T ~string | ~[]byte](input T) commandStderr {
	if len(input) > maxCommandDiagnosticBytes {
		return commandStderr{omitted: true}
	}
	return commandStderr{text: string(input)}
}

func (e *Error) setDisplay(redactor *redact.Redactor, stderr commandStderr) {
	masked := e.display(redactor, stderr)
	e.maskedOutput = &masked
}

func (e *Error) display(redactor *redact.Redactor, stderr commandStderr) string {
	if len(e.stdout) > maxCommandDiagnosticBytes {
		return displayOmittedCommand(redactor, nil, e.err)
	}
	if stderr.omitted {
		return displayOmittedCommand(redactor, e.stdout, e.err)
	}
	rawCause := e.err.Error()
	if len(rawCause) > maxCommandDiagnosticBytes {
		return displayOmittedCommand(redactor, e.stdout, e.err)
	}
	if display, fits := maskedCommandDisplay(
		redactor,
		string(e.stdout),
		stderr.text,
		rawCause,
	); fits {
		return display
	}
	return displayOmittedCommand(redactor, e.stdout, e.err)
}

func displayOmittedCommand(redactor *redact.Redactor, output []byte, err error) string {
	cause := causeAfterOmission(redactor, err)
	stdout := completeOutputBeforeOmission(redactor, string(output)+"\n")
	display, fits := maskedCommandDisplay(redactor, stdout, omittedCommandDiagnostic, cause)
	if fits {
		return display
	}
	display, _ = boundedDisplay(omittedCommandDiagnostic, "\n", cause)
	return display
}

func completeOutputBeforeOmission(redactor *redact.Redactor, output string) string {
	cutoff := omissionFramingCutoff(output)
	// Do not flush: a pending registered-value prefix may continue in omitted output.
	prefix := diagnosticredact.Stream(redactor).RedactChunk(output[:cutoff])
	if cutoff == len(output) {
		return diagnosticredact.Records(redactor, strings.TrimSuffix(prefix, "\n"))
	}
	mask, _ := json.Marshal(redactor.Mask())
	return diagnosticredact.Records(redactor, prefix) + string(mask)
}

func omissionFramingCutoff(output string) int {
	const streamLineLimit = 16 << 10
	start, opener := 0, -1
	for start < len(output) {
		end := strings.IndexAny(output[start:], "\r\n") + start
		if end < start {
			end = len(output)
		}
		if opener < 0 && strings.ContainsAny(output[start:end], "{[") {
			opener = start
		}
		if end-start > streamLineLimit && opener >= 0 {
			// Without the original framing, only the end of capture is a safe boundary.
			return opener
		}
		start = end + 1
	}
	return len(output)
}

func causeAfterOmission(redactor *redact.Redactor, err error) string {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.Error()
	}
	// An arbitrary error message may continue a field in the omitted output.
	return "command failed: " + redactor.Mask()
}

func maskedCommandDisplay(redactor *redact.Redactor, stdout, stderr, cause string) (string, bool) {
	output, fits := boundedDisplay(
		lineTerminated(stdout),
		lineTerminated(stderr),
		cause,
	)
	if !fits {
		return "", false
	}
	return boundedDisplay(diagnosticredact.Record(redactor, output))
}

func boundedDisplay(parts ...string) (string, bool) {
	remaining := maxCommandDiagnosticBytes
	for _, part := range parts {
		if len(part) > remaining {
			return "", false
		}
		remaining -= len(part)
	}
	return strings.Join(parts, ""), true
}

func lineTerminated(output string) string {
	if output == "" {
		return ""
	}
	return output + "\n"
}

const (
	maxCommandDiagnosticBytes = 64 << 10
	omittedCommandDiagnostic  = "[command diagnostic omitted: size limit]"
)

func commandErrorOutput(stdout, stderr, cause string) string {
	message := ""
	if stdout != "" {
		message += stdout + "\n"
	}
	if stderr != "" {
		message += stderr + "\n"
	}
	return message + cause
}

func formatTaskkillDiagnostic(pid int, err error, output []byte) error {
	detail := omittedCommandDiagnostic
	if len(output) <= maxCommandDiagnosticBytes {
		detail = truncateOutput(diagnosticredact.EnvironmentRecord(string(output)))
	}
	return fmt.Errorf("taskkill /PID %d /T /F: %w: %s", pid, err, detail)
}

func truncateOutput(output string) string {
	const maxOutput = 256
	if len(output) > maxOutput {
		return string(completeUTF8Prefix([]byte(output[:maxOutput]))) + "..."
	}
	return output
}

func Exists(cmd string) bool {
	_, err := exec.LookPath(cmd)
	return err == nil
}

func ExistsForUser(cmd, user string) bool {
	command := "which " + cmd
	var err error
	if user == "" {
		return Exists(cmd)
	}

	su := exec.Command("su", user, "-l", "-c", command) //nolint:gosec // fixed binary
	_, err = su.CombinedOutput()
	return err == nil
}
