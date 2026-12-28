package log

import (
	"context"
	"log/slog"
	"maps"
	"slices"

	"github.com/devsy-org/devsy/logging"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

const zapTraceLevel = zapcore.DebugLevel - 1

// LevelFromString parses a level name into the zap level providers expect.
func LevelFromString(value string) (zapcore.Level, bool) {
	level, ok := parseLevel(value)
	return toZapLevel(level), ok
}

// Underlying returns a *zap.Logger that writes through the package logger.
func Underlying() *zap.Logger {
	return zap.New(slogCore{})
}

func toZapLevel(level slog.Level) zapcore.Level {
	switch {
	case level < slog.LevelDebug:
		return zapTraceLevel
	case level < slog.LevelInfo:
		return zapcore.DebugLevel
	case level < slog.LevelWarn:
		return zapcore.InfoLevel
	case level < slog.LevelError:
		return zapcore.WarnLevel
	case level < logging.LevelFatal:
		return zapcore.ErrorLevel
	default:
		return zapcore.FatalLevel
	}
}

func fromZapLevel(level zapcore.Level) slog.Level {
	switch {
	case level < zapcore.DebugLevel:
		return logging.LevelTrace
	case level == zapcore.DebugLevel:
		return slog.LevelDebug
	case level == zapcore.InfoLevel:
		return slog.LevelInfo
	case level == zapcore.WarnLevel:
		return slog.LevelWarn
	case level == zapcore.ErrorLevel:
		return slog.LevelError
	default:
		return logging.LevelFatal
	}
}

type slogCore struct{ fields []zapcore.Field }

func (c slogCore) Enabled(level zapcore.Level) bool {
	return enabled(fromZapLevel(level))
}

func (c slogCore) With(fields []zapcore.Field) zapcore.Core {
	return slogCore{fields: slices.Concat(c.fields, fields)}
}

func (c slogCore) Check(
	entry zapcore.Entry,
	checked *zapcore.CheckedEntry,
) *zapcore.CheckedEntry {
	if c.Enabled(entry.Level) {
		return checked.AddCore(entry, c)
	}
	return checked
}

func (c slogCore) Write(entry zapcore.Entry, fields []zapcore.Field) error {
	record := slog.NewRecord(entry.Time, fromZapLevel(entry.Level), entry.Message, 0)
	if entry.LoggerName != "" {
		record.AddAttrs(slog.String("logger", entry.LoggerName))
	}
	record.AddAttrs(slogAttrs(slices.Concat(c.fields, fields))...)
	if entry.Stack != "" {
		record.AddAttrs(slog.String("stacktrace", entry.Stack))
	}
	err := current.Load().Handler().Handle(context.Background(), record)
	if entry.Level > zapcore.ErrorLevel {
		_ = Sync()
	}
	return err
}

func (c slogCore) Sync() error { return Sync() }

func slogAttrs(fields []zapcore.Field) []slog.Attr {
	var attrs []slog.Attr
	for i, field := range fields {
		if field.Type == zapcore.NamespaceType {
			return append(attrs, slog.Attr{
				Key:   field.Key,
				Value: slog.GroupValue(slogAttrs(fields[i+1:])...),
			})
		}
		encoded := zapcore.NewMapObjectEncoder()
		field.AddTo(encoded)
		for _, key := range slices.Sorted(maps.Keys(encoded.Fields)) {
			attrs = append(attrs, slog.Any(key, encoded.Fields[key]))
		}
	}
	return attrs
}

type zapHandler struct{ core zapcore.Core }

func (h zapHandler) Enabled(_ context.Context, level slog.Level) bool {
	return h.core.Enabled(toZapLevel(level))
}

func (h zapHandler) Handle(_ context.Context, record slog.Record) error {
	var attrs []slog.Attr
	record.Attrs(func(attr slog.Attr) bool {
		attrs = append(attrs, attr)
		return true
	})
	entry := zapcore.Entry{
		Level:   toZapLevel(record.Level),
		Time:    record.Time,
		Message: record.Message,
	}
	return h.core.Write(entry, zapFields(attrs))
}

func (h zapHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return zapHandler{core: h.core.With(zapFields(attrs))}
}

func (h zapHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}
	return zapHandler{core: h.core.With([]zapcore.Field{zap.Namespace(name)})}
}

type zapGroup []slog.Attr

func (g zapGroup) MarshalLogObject(encoder zapcore.ObjectEncoder) error {
	for _, field := range zapFields(g) {
		field.AddTo(encoder)
	}
	return nil
}

func zapFields(attrs []slog.Attr) []zapcore.Field {
	fields := make([]zapcore.Field, 0, len(attrs))
	for _, attr := range attrs {
		value := attr.Value.Resolve()
		switch {
		case value.Kind() != slog.KindGroup:
			fields = append(fields, zap.Any(attr.Key, value.Any()))
		case attr.Key == "":
			fields = append(fields, zapFields(value.Group())...)
		default:
			fields = append(fields, zap.Object(attr.Key, zapGroup(value.Group())))
		}
	}
	return fields
}
