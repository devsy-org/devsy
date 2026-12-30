package log

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/logging"
)

const timestampLayout = "2006-01-02T15:04:05.000Z0700"

func newHandler(format string, out io.Writer) slog.Handler {
	switch resolveFormat(format) {
	case formatJSON:
		return slog.NewJSONHandler(out, handlerOptions(formatJSON, timestampLayout))
	case "logfmt":
		return slog.NewTextHandler(out, handlerOptions("logfmt", time.RFC3339))
	default:
		return &consoleHandler{out: out, color: colorEnabled()}
	}
}

func handlerOptions(format, layout string) *slog.HandlerOptions {
	return &slog.HandlerOptions{
		Level: levelVar,
		ReplaceAttr: func(groups []string, attr slog.Attr) slog.Attr {
			if len(groups) == 0 {
				attr = envelopeAttr(attr, layout)
			}
			if format == formatJSON && attr.Value.Kind() == slog.KindDuration {
				return slog.Float64(attr.Key, attr.Value.Duration().Seconds())
			}
			return readableAttr(attr)
		},
	}
}

func envelopeAttr(attr slog.Attr, layout string) slog.Attr {
	switch value := attr.Value.Any().(type) {
	case time.Time:
		if attr.Key == slog.TimeKey {
			return slog.String("ts", value.Format(layout))
		}
	case slog.Level:
		if attr.Key == slog.LevelKey {
			return slog.String(slog.LevelKey, logging.LevelName(value))
		}
	}
	return attr
}

func readableAttr(attr slog.Attr) slog.Attr {
	if attr.Value.Kind() == slog.KindDuration {
		return slog.String(attr.Key, attr.Value.Duration().String())
	}
	if attr.Value.Kind() != slog.KindAny {
		return attr
	}
	switch attr.Value.Any().(type) {
	case error, json.Marshaler:
		return attr
	case fmt.Stringer:
		return slog.String(attr.Key, fmt.Sprint(attr.Value.Any()))
	default:
		return attr
	}
}

type consoleHandler struct {
	out     io.Writer
	color   bool
	derived []func(slog.Handler) slog.Handler
}

func (h *consoleHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= levelVar.Level()
}

func (h *consoleHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	attrs = captureAttrs(attrs)
	return h.derive(func(next slog.Handler) slog.Handler { return next.WithAttrs(attrs) })
}

func (h *consoleHandler) WithGroup(name string) slog.Handler {
	return h.derive(func(next slog.Handler) slog.Handler { return next.WithGroup(name) })
}

func (h *consoleHandler) Handle(ctx context.Context, record slog.Record) error {
	fields, err := h.fields(ctx, record)
	if err != nil {
		return err
	}
	line := record.Time.Format(timestampLayout) + "\t" + h.levelLabel(record.Level) +
		"\t" + record.Message
	if fields != "{}" {
		line += "\t" + fields
	}
	_, err = io.WriteString(h.out, line+"\n")
	return err
}

func (h *consoleHandler) derive(step func(slog.Handler) slog.Handler) slog.Handler {
	derived := slices.Concat(h.derived, []func(slog.Handler) slog.Handler{step})
	return &consoleHandler{out: h.out, color: h.color, derived: derived}
}

func (h *consoleHandler) fields(ctx context.Context, record slog.Record) (string, error) {
	var buf bytes.Buffer
	envelope := map[string]bool{}
	var handler slog.Handler = slog.NewJSONHandler(&buf, &slog.HandlerOptions{
		ReplaceAttr: func(groups []string, attr slog.Attr) slog.Attr {
			if len(groups) == 0 && envelope[attr.Key] {
				delete(envelope, attr.Key)
				return slog.Attr{}
			}
			return readableAttr(attr)
		},
	})
	for _, step := range h.derived {
		handler = step(handler)
	}
	envelope[slog.LevelKey] = true
	envelope[slog.MessageKey] = true
	record.Time = time.Time{}
	if err := handler.Handle(ctx, record); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func captureAttrs(attrs []slog.Attr) []slog.Attr {
	captured := make([]slog.Attr, len(attrs))
	for i, attr := range attrs {
		attr.Value = attr.Value.Resolve()
		if attr.Value.Kind() == slog.KindGroup {
			attr.Value = slog.GroupValue(captureAttrs(attr.Value.Group())...)
		}
		captured[i] = snapshotAttr(readableAttr(attr))
	}
	return captured
}

func snapshotAttr(attr slog.Attr) slog.Attr {
	if attr.Value.Kind() != slog.KindAny {
		return attr
	}
	value := attr.Value.Any()
	_, marshals := value.(json.Marshaler)
	if failure, ok := value.(error); ok && !marshals {
		return slog.String(attr.Key, fmt.Sprint(failure))
	}
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return slog.String(attr.Key, "!ERROR:"+err.Error())
	}
	return slog.Any(attr.Key, json.RawMessage(bytes.TrimSpace(buf.Bytes())))
}

func (h *consoleHandler) levelLabel(level slog.Level) string {
	label := strings.ToUpper(logging.LevelName(level))
	if !h.color {
		return label
	}
	return "\x1b[" + levelColor(level) + "m" + label + "\x1b[0m"
}

func levelColor(level slog.Level) string {
	switch {
	case level >= slog.LevelError:
		return "31"
	case level >= slog.LevelWarn:
		return "33"
	case level >= slog.LevelInfo:
		return "34"
	default:
		return "35"
	}
}
