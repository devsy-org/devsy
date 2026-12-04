package command

import (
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
	wrapped.setDisplay(redactor, wrapped.displayStderr(), maxCommandDiagnosticBytes)
	return wrapped
}

func WrapCombinedOutputError(output string, err error, environment []string) error {
	if err == nil {
		return nil
	}
	redactor := redact.New(redact.Options{Environment: environment})
	captured := combinedCapture(output)
	if len(output) > maxCommandDiagnosticBytes {
		if captured == "" && onlyExitStatus(err) {
			return err
		}
		return combinedError(captured, omittedCombinedDisplay(redactor, "", err), err)
	}
	display, fits := maskedCombinedDisplay(redactor, output, err)
	if !fits {
		prefix := completeOutputBeforeOmission(redactor, output)
		return combinedError(captured, omittedCombinedDisplay(redactor, prefix, err), err)
	}
	if captured == "" && display == err.Error() {
		return err
	}
	return combinedError(captured, display, err)
}

func combinedCapture(output string) string {
	if strings.TrimSpace(output) == "" {
		return ""
	}
	return output
}

func maskedCombinedDisplay(redactor *redact.Redactor, output string, err error) (string, bool) {
	cause, status := commandCause(err)
	if output == "" {
		return maskedDisplay(redactor, status, cause)
	}
	if strings.TrimSpace(output) == "" {
		if redactor.RedactRegistered(output) == output {
			return maskedDisplay(redactor, status, cause)
		}
	}
	if cause == "" {
		if status == "" {
			return maskedDisplay(redactor, status, output)
		}
		return maskedCombinedExitDisplay(redactor, output, status)
	}
	return maskedDisplay(redactor, status, output, ": ", cause)
}

func onlyExitStatus(err error) bool {
	cause, status := commandCause(err)
	return cause == "" && status != ""
}

func maskedCombinedExitDisplay(redactor *redact.Redactor, output, status string) (string, bool) {
	masked := strings.TrimSpace(diagnosticredact.Record(redactor, output))
	if masked == "" {
		return boundedDisplay(status)
	}
	return boundedDisplay(masked, ": ", status)
}

func omittedCombinedDisplay(redactor *redact.Redactor, prefix string, err error) string {
	cause := causeAfterOmission(redactor, err)
	display, fits := boundedDisplay(
		lineTerminated(prefix), omittedCommandDiagnostic, ": ", cause,
	)
	if !fits {
		display, _ = boundedDisplay(omittedCommandDiagnostic, ": ", cause)
	}
	return display
}

func combinedError(output, display string, err error) *Error {
	return &Error{captured: &output, maskedOutput: &display, err: err}
}

type Error struct {
	stdout       []byte
	captured     *string
	maskedOutput *string
	err          error
}

func (e *Error) Error() string {
	if e.maskedOutput != nil {
		return *e.maskedOutput
	}
	redactor := redact.New(redact.Options{Environment: os.Environ()})
	return e.display(redactor, e.displayStderr(), maxCommandDiagnosticBytes)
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
	if e.captured != nil {
		if *e.captured == "" {
			return e.err.Error()
		}
		return *e.captured + ": " + e.err.Error()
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

func (e *Error) setDisplay(redactor *redact.Redactor, stderr commandStderr, budget displayBudget) {
	masked := e.display(redactor, stderr, budget)
	e.maskedOutput = &masked
}

func (e *Error) display(
	redactor *redact.Redactor,
	stderr commandStderr,
	budget displayBudget,
) string {
	if len(e.stdout) > int(budget) {
		return budget.omittedCommand(redactor, nil, e.err)
	}
	if stderr.omitted {
		return budget.omittedCommand(redactor, e.stdout, e.err)
	}
	cause, status := commandCause(e.err)
	parts := commandDisplayParts(string(e.stdout), stderr.text, cause)
	if display, fits := budget.masked(redactor, status, parts...); fits {
		return display
	}
	return budget.omittedCommand(redactor, e.stdout, e.err)
}

func commandDisplayParts(stdout, stderr, cause string) []string {
	if cause != "" {
		return []string{lineTerminated(stdout), lineTerminated(stderr), cause}
	}
	if stderr != "" {
		return []string{lineTerminated(stdout), stderr}
	}
	return []string{stdout}
}

func (budget displayBudget) omittedCommand(
	redactor *redact.Redactor,
	output []byte,
	err error,
) string {
	cause := causeAfterOmission(redactor, err)
	stdout := completeOutputBeforeOmission(redactor, lineTerminated(string(output)))
	if display, fits := budget.join(
		lineTerminated(stdout),
		omittedCommandDiagnostic,
		"\n",
		cause,
	); fits {
		return display
	}
	display, _ := budget.join(omittedCommandDiagnostic, "\n", cause)
	return display
}

func completeOutputBeforeOmission(redactor *redact.Redactor, output string) string {
	safe := diagnosticredact.Stream(redactor).RedactChunk(output)
	if safe == output {
		return diagnosticredact.Record(redactor, strings.TrimSuffix(output, "\n"))
	}
	// The stream may rewrite a line. Keep only original bytes before that line.
	cut := commonPrefixLength(output, safe)
	if opener := strings.IndexAny(output[:cut], "{[\\"); opener >= 0 {
		cut = opener
	}
	line := strings.LastIndexAny(output[:cut], "\r\n") + 1
	return diagnosticredact.Record(redactor, output[:line]) + redactor.Mask()
}

func commonPrefixLength(raw, masked string) int {
	for i := range min(len(raw), len(masked)) {
		if raw[i] != masked[i] {
			return i
		}
	}
	return min(len(raw), len(masked))
}

func causeAfterOmission(redactor *redact.Redactor, err error) string {
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		return exit.Error()
	}
	// An arbitrary error message may continue a field in the omitted output.
	return "command failed: " + redactor.Mask()
}

func commandCause(err error) (cause, status string) {
	cause = err.Error()
	if exit, ok := errors.AsType[*exec.ExitError](err); ok {
		status = exit.Error()
		if cause == status {
			cause = ""
		}
	}
	return cause, status
}

func maskedDisplay(redactor *redact.Redactor, status string, parts ...string) (string, bool) {
	return displayBudget(maxCommandDiagnosticBytes).masked(redactor, status, parts...)
}

func (budget displayBudget) masked(
	redactor *redact.Redactor,
	status string,
	parts ...string,
) (string, bool) {
	output, fits := budget.join(parts...)
	if !fits {
		return "", false
	}
	masked := diagnosticredact.Record(redactor, output)
	if status == "" || masked == "" {
		return budget.join(masked, status)
	}
	return budget.join(lineTerminated(masked), status)
}

type displayBudget int

func boundedDisplay(parts ...string) (string, bool) {
	return displayBudget(maxCommandDiagnosticBytes).join(parts...)
}

func (budget displayBudget) join(parts ...string) (string, bool) {
	remaining := int(budget)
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
