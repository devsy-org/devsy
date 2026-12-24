package devsy

import (
	"errors"
	"fmt"
	"strings"
)

const (
	CodeWorkspaceNotFound       = "workspace_not_found"
	CodeWorkspaceNotRunning     = "workspace_not_running"
	CodeBuildFailedRecoverable  = "BUILD_FAILED_RECOVERABLE"
	CodeDockerDaemonUnreachable = "docker_daemon_unreachable"
	CodeWorkspaceNameTaken      = "workspace_exists"
	CodeWorkspaceUntrusted      = "workspace_untrusted"
	CodeCLITooOld               = "cli_too_old"
	codeUnknown                 = "UNKNOWN"
	commandExitMessagePrefix    = "SSH command failed with exit code "
)

var (
	ErrNotFound   = errors.New("workspace not found")
	ErrNotRunning = errors.New("workspace is not running")
	ErrExists     = errors.New("workspace already exists")
	ErrUntrusted  = errors.New("workspace source is not trusted")
	ErrCLITooOld  = errors.New("the devsy CLI is too old for this SDK")
)

var sentinels = map[string]error{
	CodeWorkspaceNotFound:   ErrNotFound,
	CodeWorkspaceNotRunning: ErrNotRunning,
	CodeWorkspaceNameTaken:  ErrExists,
	CodeWorkspaceUntrusted:  ErrUntrusted,
	CodeCLITooOld:           ErrCLITooOld,
}

type Error struct {
	Code     string
	Message  string
	Hint     string
	ExitCode int
}

func (e *Error) Error() string {
	if e.Hint == "" {
		return "devsy: " + e.Message
	}
	return "devsy: " + e.Message + " (" + e.Hint + ")"
}

func (e *Error) Is(target error) bool {
	sentinel, ok := sentinels[e.Code]
	return ok && sentinel == target
}

type ExitError struct {
	Code int
}

func (e *ExitError) Error() string {
	return fmt.Sprintf("command exited with status %d", e.Code)
}

func needsNewerCLI(message string) bool {
	return strings.Contains(message, "unknown flag: --no-host-credentials") ||
		strings.Contains(message, "unknown flag: --require-trust") ||
		strings.Contains(message, "unknown flag: --trust")
}

func toError(env *envelope, exitCode int, stderr string) error {
	if env == nil {
		if needsNewerCLI(stderr) {
			return &Error{
				Code:     CodeCLITooOld,
				Message:  ErrCLITooOld.Error(),
				Hint:     "update to devsy 1.33.0 or later",
				ExitCode: exitCode,
			}
		}
		message := strings.TrimSpace(stderr)
		if message == "" {
			message = fmt.Sprintf("devsy exited with status %d", exitCode)
		}
		return &Error{Code: codeUnknown, Message: message, ExitCode: exitCode}
	}
	if env.Message == fmt.Sprintf("%s%d", commandExitMessagePrefix, exitCode) {
		return &ExitError{Code: exitCode}
	}
	if needsNewerCLI(env.Message) {
		return toError(nil, exitCode, env.Message)
	}
	return &Error{Code: env.Code, Message: env.Message, Hint: env.Hint, ExitCode: exitCode}
}
