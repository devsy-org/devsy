package log

import (
	"context"
	"log/slog"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/devsy-org/devsy/logging"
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
func InitTestObserved(tb testing.TB, level slog.Level) *ObservedLogs {
	tb.Helper()
	logs := &ObservedLogs{}
	replaceLogger(tb, slog.New(&observingHandler{level: level, logs: logs}))
	return logs
}

func replaceLogger(tb testing.TB, logger *slog.Logger) {
	tb.Helper()
	prev := current.Load()
	current.Store(logger)
	tb.Cleanup(func() { current.Store(prev) })
}

// LoggedEntry is one record captured by InitTestObserved.
type LoggedEntry struct {
	Level   slog.Level
	Message string
	Context []slog.Attr
}

// ContextMap returns the structured fields of the entry.
func (e LoggedEntry) ContextMap() map[string]any {
	fields := make(map[string]any, len(e.Context))
	for _, attr := range e.Context {
		fields[attr.Key] = observedValue(attr.Value)
	}
	return fields
}

func observedValue(value slog.Value) any {
	if err, ok := value.Any().(error); ok {
		return err.Error()
	}
	return value.Any()
}

// ObservedLogs holds the captured records.
type ObservedLogs struct {
	mu      sync.Mutex
	entries []LoggedEntry
}

func (o *ObservedLogs) All() []LoggedEntry {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.entries)
}

func (o *ObservedLogs) AllUntimed() []LoggedEntry { return o.All() }

func (o *ObservedLogs) Len() int { return len(o.All()) }

func (o *ObservedLogs) TakeAll() []LoggedEntry {
	o.mu.Lock()
	defer o.mu.Unlock()
	entries := o.entries
	o.entries = nil
	return entries
}

func (o *ObservedLogs) FilterMessage(message string) *ObservedLogs {
	return o.filter(func(e LoggedEntry) bool { return e.Message == message })
}

func (o *ObservedLogs) FilterMessageSnippet(snippet string) *ObservedLogs {
	return o.filter(func(e LoggedEntry) bool { return strings.Contains(e.Message, snippet) })
}

func (o *ObservedLogs) FilterLevelExact(level slog.Level) *ObservedLogs {
	return o.filter(func(e LoggedEntry) bool { return e.Level == level })
}

func (o *ObservedLogs) FilterField(field slog.Attr) *ObservedLogs {
	return o.filter(func(e LoggedEntry) bool {
		return slices.ContainsFunc(e.Context, func(attr slog.Attr) bool {
			return attr.Key == field.Key &&
				reflect.DeepEqual(attr.Value.Any(), field.Value.Any())
		})
	})
}

func (o *ObservedLogs) add(entry LoggedEntry) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.entries = append(o.entries, entry)
}

func (o *ObservedLogs) filter(keep func(LoggedEntry) bool) *ObservedLogs {
	kept := &ObservedLogs{}
	for _, entry := range o.All() {
		if keep(entry) {
			kept.entries = append(kept.entries, entry)
		}
	}
	return kept
}

type observingHandler struct {
	level slog.Level
	logs  *ObservedLogs
	attrs []slog.Attr
}

func (h *observingHandler) Enabled(_ context.Context, level slog.Level) bool {
	return level >= h.level
}

func (h *observingHandler) Handle(_ context.Context, record slog.Record) error {
	attrs := slices.Clone(h.attrs)
	record.Attrs(func(attr slog.Attr) bool {
		attrs = append(attrs, attr)
		return true
	})
	h.logs.add(LoggedEntry{Level: record.Level, Message: record.Message, Context: attrs})
	return nil
}

func (h *observingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return &observingHandler{
		level: h.level,
		logs:  h.logs,
		attrs: append(slices.Clone(h.attrs), attrs...),
	}
}

func (h *observingHandler) WithGroup(string) slog.Handler { return h }
