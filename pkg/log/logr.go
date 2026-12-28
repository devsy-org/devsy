package log

import (
	"context"
	"fmt"
	"log/slog"
	"slices"

	"github.com/devsy-org/devsy/logging"
	"github.com/go-logr/logr"
)

// LogrSink returns a logr.LogSink for Kubernetes client-go compatibility.
func LogrSink() logr.LogSink {
	return logrSink{logger: current.Load()}
}

type logrSink struct {
	logger *slog.Logger
	name   string
}

var logrLevels = []slog.Level{slog.LevelInfo, slog.LevelDebug, logging.LevelTrace}

func (s logrSink) Init(logr.RuntimeInfo) {}

func (s logrSink) Enabled(verbosity int) bool {
	return verbosity < len(logrLevels) &&
		s.logger.Enabled(context.Background(), logrLevels[max(verbosity, 0)])
}

func (s logrSink) Info(verbosity int, msg string, keysAndValues ...any) {
	if s.Enabled(verbosity) {
		s.log(logrLevels[max(verbosity, 0)], msg, marshaled(keysAndValues))
	}
}

func (s logrSink) Error(err error, msg string, keysAndValues ...any) {
	s.log(slog.LevelError, msg, append(marshaled(keysAndValues), "error", err))
}

func (s logrSink) WithValues(keysAndValues ...any) logr.LogSink {
	s.logger = s.logger.With(marshaled(keysAndValues)...)
	return s
}

func (s logrSink) WithName(name string) logr.LogSink {
	if s.name != "" {
		name = s.name + "." + name
	}
	s.name = name
	return s
}

func (s logrSink) log(level slog.Level, msg string, keysAndValues []any) {
	if s.name != "" {
		keysAndValues = append([]any{"logger", s.name}, keysAndValues...)
	}
	s.logger.Log(context.Background(), level, msg, keysAndValues...)
}

func marshaled(keysAndValues []any) []any {
	values := slices.Clone(keysAndValues)
	for i, value := range values {
		if marshaler, ok := value.(logr.Marshaler); ok {
			values[i] = marshalLog(marshaler)
		}
	}
	return values
}

func marshalLog(marshaler logr.Marshaler) (value any) {
	defer func() {
		if recovered := recover(); recovered != nil {
			value = fmt.Sprintf("PANIC=%s", recovered)
		}
	}()
	return marshaler.MarshalLog()
}
