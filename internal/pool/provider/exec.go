package provider

import (
	"errors"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	DefaultExecTimeout   = 30 * time.Second
	MaxExecTimeout       = time.Hour
	DefaultExecOutputCap = 64 << 10
	MaxExecOutputCap     = 1 << 20
	MaxExecStdin         = 1 << 20
)

// ErrInvalidExec reports an invalid command, environment or input.
var ErrInvalidExec = errors.New("exec request is not valid")

// ErrNotRunning reports that the session's workspace exists but is not running.
var ErrNotRunning = errors.New("session workspace is not running")

// ExecRequest describes an argv-based command. Unset takes precedence over Env.
// With Unset, the executable cannot contain "=" because env parses it as an
// assignment, and Env cannot set PATH because the env helper is found through
// the request's PATH.
// Timeout defaults to 30 seconds and is capped at one hour. MaxStdout and
// MaxStderr are byte limits per stream, defaulting to 64 KiB and capped at 1 MiB.
// UseContextDeadline leaves timeout enforcement to the caller.
// Stdin is limited to 1 MiB. Empty input leaves stdin disconnected.
type ExecRequest struct {
	Argv               []string
	Env                map[string]string
	Unset              []string
	Timeout            time.Duration
	UseContextDeadline bool
	MaxStdout          int
	MaxStderr          int
	Stdin              []byte
	Output             func(stream string, data []byte)
}

// ExecResult contains the last bytes of each stream, up to the requested cap.
// ExitCode is meaningful only on a nil error and when TimedOut is false.
type ExecResult struct {
	ExitCode        int
	Stdout          []byte
	Stderr          []byte
	StdoutTruncated bool
	StderrTruncated bool
	TimedOut        bool
}

var execEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// ValidExecEnvName reports whether name can be set for an exec request.
func ValidExecEnvName(name string) bool { return execEnvName.MatchString(name) }

// CheckExec validates a request without including its contents in errors.
func CheckExec(req ExecRequest) error {
	if len(req.Stdin) > MaxExecStdin {
		return ErrInvalidExec
	}
	if len(req.Argv) == 0 || req.Argv[0] == "" || strings.HasPrefix(req.Argv[0], "-") {
		return ErrInvalidExec
	}
	for _, arg := range req.Argv {
		if strings.ContainsRune(arg, 0) {
			return ErrInvalidExec
		}
	}
	return checkExecEnv(req)
}

func checkExecEnv(req ExecRequest) error {
	if len(req.Unset) != 0 && (strings.ContainsRune(req.Argv[0], '=') || hasPathEnv(req)) {
		return ErrInvalidExec
	}
	if !validExecEnv(req.Env) || !validExecUnset(req.Unset) {
		return ErrInvalidExec
	}
	return nil
}

func validExecEnv(env map[string]string) bool {
	for name, value := range env {
		if !execEnvName.MatchString(name) || strings.ContainsRune(value, 0) {
			return false
		}
	}
	return true
}

func validExecUnset(names []string) bool {
	return !slices.ContainsFunc(names, func(name string) bool {
		return !execEnvName.MatchString(name)
	})
}

func hasPathEnv(req ExecRequest) bool {
	_, ok := req.Env["PATH"]
	return ok
}

// ClampExecTimeout uses the default for non-positive values.
func ClampExecTimeout(timeout time.Duration) time.Duration {
	if timeout <= 0 {
		return DefaultExecTimeout
	}
	return min(timeout, MaxExecTimeout)
}

// ClampExecOutputCap uses the default for non-positive byte limits.
func ClampExecOutputCap(capacity int) int {
	if capacity <= 0 {
		return DefaultExecOutputCap
	}
	return min(capacity, MaxExecOutputCap)
}
