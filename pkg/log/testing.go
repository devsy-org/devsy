package log

import (
	"log/slog"
	"testing"

	"github.com/devsy-org/devsy/logging"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
)

// InitTest replaces the package-level logger with a test logger.
// Log output is captured by t.Log() and only shown on test failure.
func InitTest(tb testing.TB) {
	tb.Helper()
	replaceLogger(tb, slog.New(slog.NewTextHandler(tb.Output(), &slog.HandlerOptions{
		Level: logging.LevelTrace,
	})))
}

// InitTestObserved replaces the package-level logger with an observable
// logger at the given level. The returned ObservedLogs can be used to
// assert that specific log messages were emitted.
func InitTestObserved(tb testing.TB, level zapcore.Level) *observer.ObservedLogs {
	tb.Helper()
	core, logs := observer.New(level)
	replaceLogger(tb, slog.New(zapHandler{core: core}))
	return logs
}

func replaceLogger(tb testing.TB, logger *slog.Logger) {
	tb.Helper()
	prev := current.Load()
	current.Store(logger)
	tb.Cleanup(func() { current.Store(prev) })
}
