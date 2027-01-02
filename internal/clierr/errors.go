// Package clierr classifies CLI errors into stable codes.
package clierr

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/devsy-org/devsy/internal/imagepolicy"
	"github.com/devsy-org/devsy/internal/secrets"
	"github.com/devsy-org/devsy/pkg/command"
)

type Code string

const (
	dockerDaemonUnavailableMessage      = "Docker daemon is unavailable."
	CodeRateLimited                Code = "RATE_LIMITED"
	CodePanic                      Code = "PANIC"
	CodeUnknown                    Code = "UNKNOWN"
	CodeBuildFailedRecoverable     Code = "BUILD_FAILED_RECOVERABLE"
	CodeDockerDaemonUnreachable    Code = "docker_daemon_unreachable"
	CodeCanceled                   Code = "canceled"
	CodeDeadlineExceeded           Code = "deadline_exceeded"
	CodeUnlockRequired             Code = "unlock_required"
	CodeUnlockFailed               Code = "unlock_failed"
	CodeSecretBackendUnavailable   Code = "secret_backend_unavailable"
	CodeSecretStoreCorrupt         Code = "secret_store_corrupt"
	CodeSecretNotFound             Code = "secret_not_found"
	CodeWorkspaceNotRunning        Code = "workspace_not_running"
	CodeConnectionLost             Code = "connection_lost"
	CodeWorkspaceUntrusted         Code = "workspace_untrusted"
	CodeWorkspaceNotFound          Code = "workspace_not_found"
	CodeVersionListUnsupported     Code = "provider_version_listing_unsupported"
	CodeProviderIncompatible       Code = "provider_incompatible"
	CodeProviderRetired            Code = "provider_retired"
	CodeAgentTaskWaiting           Code = "agent_task_waiting"
	CodeAgentTaskNotDone           Code = "agent_task_not_done"
	CodeImageNotAllowed            Code = "image_not_allowed"
)

type CLIError struct {
	Code    Code              `json:"code"`
	Message string            `json:"message"`
	Hint    string            `json:"hint,omitempty"`
	Context map[string]string `json:"context,omitempty"`

	wrapped error
}

func NewPanic(recovered any) *CLIError {
	return &CLIError{
		Code:    CodePanic,
		Message: fmt.Sprintf("internal error: %v", recovered),
		wrapped: fmt.Errorf("panic: %v", recovered),
	}
}

func NewProviderIncompatible(name, providerVersion, requires, devsyVersion string) *CLIError {
	subject := "Provider " + name
	if providerVersion != "" {
		subject += " " + providerVersion
	}
	return &CLIError{
		Code: CodeProviderIncompatible,
		Message: fmt.Sprintf(
			"%s needs Devsy %s, and this is Devsy %s.",
			subject, requires, devsyVersion,
		),
		Hint: "Update Devsy, or pick a provider version that fits: 'devsy provider versions " +
			name + "' marks them.",
		Context: map[string]string{
			"provider":        name,
			"providerVersion": providerVersion,
			"requires":        requires,
			"devsyVersion":    devsyVersion,
		},
	}
}

func NewProviderRetired(name, replacedBy, reason, source string) *CLIError {
	message := "Provider " + name + " is retired and gets no more releases."
	if reason != "" {
		message += " " + reason
	}
	hint := "To install it anyway, run 'devsy provider add " + source + "'."
	if replacedBy != "" {
		hint = "Use its replacement: 'devsy provider add " + replacedBy + "'. " + hint
	}
	return &CLIError{
		Code:    CodeProviderRetired,
		Message: message,
		Hint:    hint,
		Context: map[string]string{"provider": name, "replacedBy": replacedBy},
	}
}

func NewWorkspaceNotFound(message string) *CLIError {
	return &CLIError{
		Code:    CodeWorkspaceNotFound,
		Message: message,
		Hint:    workspaceNotFoundHint,
		wrapped: ErrWorkspaceNotFound,
	}
}

func (e *CLIError) Error() string {
	if e == nil {
		return ""
	}
	return e.Message
}

func (e *CLIError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.wrapped
}

func (e *CLIError) MarshalJSON() ([]byte, error) {
	return json.Marshal(struct {
		Code    Code              `json:"code"`
		Message string            `json:"message"`
		Hint    string            `json:"hint,omitempty"`
		Context map[string]string `json:"context,omitempty"`
	}{Code: e.Code, Message: e.Message, Hint: e.Hint, Context: e.Context})
}

var ErrRateLimited = errors.New("rate limited")

var ErrWorkspaceNotRunning = errors.New("workspace is not running")

var ErrConnectionLost = errors.New("lost the connection to the workspace")

var ErrWorkspaceNotFound = errors.New("workspace not found")

var ErrVersionListUnsupported = errors.New("provider source does not support version listing")

const workspaceNotFoundHint = "Run 'devsy workspace list' to see existing workspaces."

var ErrBuildFailedRecoverable = errors.New("dev container build failed")

type recoverableBuildError struct{ err error }

func (e recoverableBuildError) Error() string { return e.err.Error() }
func (e recoverableBuildError) Unwrap() error { return e.err }
func (e recoverableBuildError) Is(target error) bool {
	return target == ErrBuildFailedRecoverable
}

func Recoverable(err error) error {
	if err == nil {
		return nil
	}
	return recoverableBuildError{err: err}
}

// WithContext returns err classified, with values added to its context. Keys
// the error already carries are kept. The original error stays in the chain.
func WithContext(err error, values map[string]string) error {
	if err == nil || len(values) == 0 {
		return err
	}
	classified := Classify(err)
	merged := make(map[string]string, len(classified.Context)+len(values))
	maps.Copy(merged, values)
	maps.Copy(merged, classified.Context)

	return &CLIError{
		Code:    classified.Code,
		Message: classified.Message,
		Hint:    classified.Hint,
		Context: merged,
		wrapped: err,
	}
}

func Classify(err error) *CLIError {
	if err == nil {
		return nil
	}

	var cliErr *CLIError
	if errors.As(err, &cliErr) && cliErr != nil {
		return cliErr
	}

	for _, classify := range classifiers {
		if classified := classify(err); classified != nil {
			return classified
		}
	}

	code, hint := matchStartFailure(err.Error())
	if code == "" {
		code = CodeUnknown
	}
	return &CLIError{Code: code, Message: err.Error(), Hint: hint, wrapped: err}
}

var classifiers = []func(error) *CLIError{
	classifySecretError,
	classifyBuildFailure,
	classifyRateLimit,
	classifyNotRunning,
	classifyConnectionLost,
	classifyNotFound,
	classifyImageNotAllowed,
	classifyVersionListUnsupported,
	classifyContextError,
	classifyDockerDaemonError,
}

func classifyBuildFailure(err error) *CLIError {
	if !errors.Is(err, ErrBuildFailedRecoverable) {
		return nil
	}
	classified := &CLIError{
		Code:    CodeBuildFailedRecoverable,
		Message: err.Error(),
		wrapped: err,
	}
	if cause, hint := matchStartFailure(err.Error()); cause != "" {
		classified.Hint = hint
		classified.Context = map[string]string{causeContextKey: string(cause)}
	}
	return classified
}

func classifyConnectionLost(err error) *CLIError {
	if !errors.Is(err, ErrConnectionLost) {
		return nil
	}
	return &CLIError{
		Code:    CodeConnectionLost,
		Message: err.Error(),
		Hint:    "Connect again. A command that was running may have been stopped.",
		wrapped: err,
	}
}

func classifyRateLimit(err error) *CLIError {
	if !errors.Is(err, ErrRateLimited) {
		return nil
	}
	return &CLIError{
		Code:    CodeRateLimited,
		Message: "Rate limited by an upstream API. Wait and retry, or authenticate for a higher limit.",
		wrapped: err,
	}
}

func classifyNotRunning(err error) *CLIError {
	if !errors.Is(err, ErrWorkspaceNotRunning) {
		return nil
	}
	return &CLIError{
		Code:    CodeWorkspaceNotRunning,
		Message: err.Error(),
		Hint:    "Start the workspace with 'devsy workspace up', then retry.",
		wrapped: err,
	}
}

func classifyNotFound(err error) *CLIError {
	if !errors.Is(err, ErrWorkspaceNotFound) {
		return nil
	}
	classified := NewWorkspaceNotFound(err.Error())
	classified.wrapped = err
	return classified
}

func classifyVersionListUnsupported(err error) *CLIError {
	if !errors.Is(err, ErrVersionListUnsupported) {
		return nil
	}
	return &CLIError{Code: CodeVersionListUnsupported, Message: err.Error(), wrapped: err}
}

// classifyImageNotAllowed matches by text because the refusal is raised by the
// agent and reaches the CLI as a message.
func classifyImageNotAllowed(err error) *CLIError {
	if !strings.Contains(err.Error(), imagepolicy.ErrorPrefix) {
		return nil
	}
	return &CLIError{
		Code:    CodeImageNotAllowed,
		Message: err.Error(),
		Hint:    "Use an image on the workspace's allowed list, or ask whoever set the list.",
		wrapped: err,
	}
}

func classifyContextError(err error) *CLIError {
	switch {
	case errors.Is(err, context.Canceled):
		return &CLIError{
			Code:    CodeCanceled,
			Message: "Operation canceled.",
			Hint:    "Retry the operation when ready.",
			wrapped: err,
		}
	case errors.Is(err, context.DeadlineExceeded):
		return &CLIError{
			Code:    CodeDeadlineExceeded,
			Message: "Operation timed out.",
			Hint:    "Retry the operation or increase its timeout.",
			wrapped: err,
		}
	}
	return nil
}

func classifyDockerDaemonError(err error) *CLIError {
	if !command.MatchErrorOutput(err, matchesDockerDaemonError) {
		return nil
	}
	classified := &CLIError{
		Code:    CodeDockerDaemonUnreachable,
		Message: dockerDaemonUnavailableMessage,
		Hint:    "Start Docker for the selected context, then try again.",
		wrapped: err,
	}
	if command.MatchErrorOutput(err, namesPodmanSocket) {
		classified.Message = "Podman's API socket is unavailable."
		classified.Hint = "Start it with 'systemctl --user start podman.socket' " +
			"(as root, without --user) and retry."
	}
	return classified
}

func namesPodmanSocket(message string) bool {
	return strings.Contains(message, "/podman/podman.sock")
}

func matchesDockerDaemonError(message string) bool {
	message = strings.ToLower(message)
	return strings.Contains(message, "cannot connect to the docker daemon") ||
		strings.Contains(message, "is the docker daemon running") ||
		strings.Contains(message, "failed to connect to the docker api")
}

func classifySecretError(err error) *CLIError {
	for _, state := range []struct {
		target error
		code   Code
		hint   string
	}{
		{
			secrets.ErrUnlockRequired,
			CodeUnlockRequired,
			"Supply DEVSY_SECRETS_PASSPHRASE, DEVSY_SECRETS_PASSPHRASE_FILE, " +
				"a remembered credential, or run interactively.",
		},
		{secrets.ErrUnlockFailed, CodeUnlockFailed, "Verify the passphrase and encrypted store, then retry."},
		{secrets.ErrBackendUnavailable, CodeSecretBackendUnavailable, "Restore access to the secret backend and retry."},
		{secrets.ErrStoreCorrupt, CodeSecretStoreCorrupt, "Restore a valid encrypted store backup."},
		{secrets.ErrSecretNotFound, CodeSecretNotFound, "Create or repair the required secret and retry."},
	} {
		if errors.Is(err, state.target) {
			return &CLIError{Code: state.code, Message: err.Error(), Hint: state.hint, wrapped: err}
		}
	}

	return nil
}
