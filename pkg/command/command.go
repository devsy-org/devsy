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
	wrapped.setDisplay(redactor, wrapped.displayStderr(redactor))
	return wrapped
}

func WrapCombinedOutputError(output string, err error, environment []string) error {
	if err == nil {
		return nil
	}
	redactor := redact.New(redact.Options{Environment: environment})
	cause := maskDiagnostic(redactor, err.Error(), diagnosticredact.Record)
	masked := strings.TrimSpace(maskDiagnostic(redactor, output, diagnosticredact.Record))
	if masked == "" {
		if cause == err.Error() {
			return err
		}
		return &Error{maskedOutput: &cause, err: err}
	}
	return &Error{
		captured:      output,
		maskedCapture: masked,
		maskedCause:   cause,
		err:           err,
	}
}

type Error struct {
	stdout        []byte
	captured      string
	maskedCapture string
	maskedCause   string
	maskedOutput  *string
	err           error
}

func (e *Error) Error() string {
	if e.maskedOutput != nil {
		return *e.maskedOutput
	}
	if e.captured != "" {
		return e.maskedCapture + ": " + e.maskedCause
	}
	redactor := redact.New(redact.Options{Environment: os.Environ()})
	return e.display(redactor, e.displayStderr(redactor))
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

func (e *Error) displayStderr(redactor *redact.Redactor) string {
	return maskDiagnostic(redactor, e.stderrBytes(), diagnosticredact.Records)
}

func (e *Error) setDisplay(redactor *redact.Redactor, stderr string) {
	masked := e.display(redactor, stderr)
	e.maskedOutput = &masked
}

func (e *Error) display(redactor *redact.Redactor, stderr string) string {
	stdout := maskDiagnostic(redactor, e.stdout, diagnosticredact.Records)
	cause := maskDiagnostic(redactor, e.err.Error(), diagnosticredact.Records)
	output := commandErrorOutput(stdout, stderr, cause)
	return maskDiagnostic(redactor, output, diagnosticredact.Record)
}

const (
	maxCommandDiagnosticBytes = 64 << 10
	omittedCommandDiagnostic  = "[command diagnostic omitted: size limit]"
)

func maskDiagnostic[T ~string | ~[]byte](
	redactor *redact.Redactor, input T, mask func(*redact.Redactor, string) string,
) string {
	if len(input) > maxCommandDiagnosticBytes {
		return omittedCommandDiagnostic
	}
	return mask(redactor, string(input))
}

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
