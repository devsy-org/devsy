package log

import (
	"log/slog"
	"strings"

	"github.com/devsy-org/devsy/logging"
)

const DefaultLevel = LevelWarnName

const (
	LevelErrorName = "error"
	LevelWarnName  = "warn"
	LevelInfoName  = "info"
	LevelDebugName = "debug"
	LevelTraceName = "trace"
)

var validLevels = [...]string{
	LevelErrorName,
	LevelWarnName,
	LevelInfoName,
	LevelDebugName,
	LevelTraceName,
}

func LevelFromString(value string) (slog.Level, bool) {
	level, ok := logging.ParseLevel(value)
	if !ok {
		return slog.LevelError, false
	}
	return level, true
}

func ValidLevels() []string { return append([]string(nil), validLevels[:]...) }

// Verbosity levels mapped from CLI flags.
const (
	LevelTrace = 3
	LevelDebug = 2
	LevelInfo  = 1
	LevelWarn  = 1
	LevelError = 0
	LevelFatal = 0
)

// InfoEnabled reports whether info-level messages are currently logged.
func InfoEnabled() bool {
	return enabled(slog.LevelInfo)
}

// TraceEnabled reports whether trace-level messages are currently logged.
func TraceEnabled() bool {
	return enabled(logging.LevelTrace)
}

// LogLevelFlag is the flag that sets the stderr log level.
const LogLevelFlag = "--log-level"

// ForwardFlagArgs returns the flags that make a child devsy process log at the
// current level. It always names the level, so a child never falls back to its
// own DEVSY_LOG_LEVEL or default.
func ForwardFlagArgs() []string {
	return []string{LogLevelFlag, LevelString()}
}

// ForwardFlagString is ForwardFlagArgs as a shell fragment with a leading space.
func ForwardFlagString() string {
	return " " + strings.Join(ForwardFlagArgs(), " ")
}

// DebugEnabled reports whether debug-level messages are currently logged.
func DebugEnabled() bool {
	return enabled(slog.LevelDebug)
}

// LevelString returns the lowest enabled log level as a lowercase string
// (e.g. "debug", "info", "warn", "error", "fatal").
func LevelString() string {
	for _, level := range []slog.Level{
		logging.LevelTrace,
		slog.LevelDebug,
		slog.LevelInfo,
		slog.LevelWarn,
		slog.LevelError,
		logging.LevelFatal,
	} {
		if enabled(level) {
			return logging.LevelName(level)
		}
	}
	return LevelInfoName
}

// VerbosityToLevel converts a -v count (0-3) to a slog.Level.
// 0 = error+fatal only, 1 = +warn+info, 2 = +debug, 3 = trace.
func VerbosityToLevel(verbosity int) slog.Level {
	switch {
	case verbosity >= 3:
		return logging.LevelTrace
	case verbosity >= 2:
		return slog.LevelDebug
	case verbosity >= 1:
		return slog.LevelInfo
	default:
		return slog.LevelError
	}
}
