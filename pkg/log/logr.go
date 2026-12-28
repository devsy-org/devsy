package log

import (
	"context"
	"log/slog"

	"github.com/devsy-org/devsy/logging"
	"github.com/go-logr/logr"
)

// LogrSink returns a logr.LogSink for Kubernetes client-go compatibility.
func LogrSink() logr.LogSink {
	return logrSink{logger: Underlying()}
}

type logrSink struct{ logger *slog.Logger }

var logrLevels = []slog.Level{slog.LevelInfo, slog.LevelDebug, logging.LevelTrace}

func (s logrSink) Init(logr.RuntimeInfo) {}

func (s logrSink) Enabled(verbosity int) bool {
	return verbosity < len(logrLevels) &&
		s.logger.Enabled(context.Background(), logrLevels[max(verbosity, 0)])
}

func (s logrSink) Info(verbosity int, msg string, keysAndValues ...any) {
	if s.Enabled(verbosity) {
		level := logrLevels[max(verbosity, 0)]
		s.logger.Log(context.Background(), level, msg, keysAndValues...)
	}
}

func (s logrSink) Error(err error, msg string, keysAndValues ...any) {
	s.logger.Error(msg, append([]any{"error", err}, keysAndValues...)...)
}

func (s logrSink) WithValues(keysAndValues ...any) logr.LogSink {
	return logrSink{logger: s.logger.With(keysAndValues...)}
}

func (s logrSink) WithName(name string) logr.LogSink {
	return logrSink{logger: s.logger.With("logger", name)}
}
