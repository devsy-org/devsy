package log

import (
	"strings"

	"go.uber.org/zap/zapcore"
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

func LevelFromString(value string) (zapcore.Level, bool) {
	switch value {
	case LevelErrorName:
		return zapcore.ErrorLevel, true
	case LevelWarnName:
		return zapcore.WarnLevel, true
	case LevelInfoName:
		return zapcore.InfoLevel, true
	case LevelDebugName:
		return zapcore.DebugLevel, true
	case LevelTraceName:
		return zapcore.DebugLevel - 1, true
	default:
		return zapcore.ErrorLevel, false
	}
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
	return sugar.Load().Desugar().Core().Enabled(zapcore.InfoLevel)
}

// TraceEnabled reports whether trace-level messages are currently logged.
func TraceEnabled() bool {
	return sugar.Load().Desugar().Core().Enabled(zapcore.DebugLevel - 1)
}

// LogLevelFlag is the flag that sets the stderr log level.
const LogLevelFlag = "--log-level"

// ForwardFlagArgs returns the flags that make a child devsy process log at the
// current level, or nil when the level is the default.
func ForwardFlagArgs() []string {
	level := LevelString()
	if level == DefaultLevel {
		return nil
	}
	return []string{LogLevelFlag, level}
}

// ForwardFlagString is ForwardFlagArgs as a shell fragment with a leading
// space, or "" when the level is the default.
func ForwardFlagString() string {
	args := ForwardFlagArgs()
	if len(args) == 0 {
		return ""
	}
	return " " + strings.Join(args, " ")
}

// DebugEnabled reports whether debug-level messages are currently logged.
func DebugEnabled() bool {
	return sugar.Load().Desugar().Core().Enabled(zapcore.DebugLevel)
}

// LevelString returns the lowest enabled log level as a lowercase string
// (e.g. "debug", "info", "warn", "error", "fatal").
func LevelString() string {
	core := sugar.Load().Desugar().Core()
	if core.Enabled(zapcore.DebugLevel - 1) {
		return LevelTraceName
	}
	for _, l := range []zapcore.Level{
		zapcore.DebugLevel,
		zapcore.InfoLevel,
		zapcore.WarnLevel,
		zapcore.ErrorLevel,
		zapcore.FatalLevel,
	} {
		if core.Enabled(l) {
			return l.String()
		}
	}
	return "info"
}

// VerbosityToLevel converts a -v count (0-3) to a zapcore.Level.
// 0 = error+fatal only, 1 = +warn+info, 2 = +debug, 3 = trace (mapped to zap Debug-1).
func VerbosityToLevel(verbosity int) zapcore.Level {
	switch {
	case verbosity >= 3:
		// Trace: use a custom level below Debug
		return zapcore.DebugLevel - 1
	case verbosity >= 2:
		return zapcore.DebugLevel
	case verbosity >= 1:
		return zapcore.InfoLevel
	default:
		return zapcore.ErrorLevel
	}
}
