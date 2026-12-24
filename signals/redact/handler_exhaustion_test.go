package redact

import (
	"context"
	"log/slog"
	"testing"
	"time"
)

type selfValuer struct{ calls *int }

func (v selfValuer) LogValue() slog.Value {
	*v.calls++
	return slog.AnyValue(v)
}

func countNestedMarkers(attrs []slog.Attr, mask string) int {
	total := 0
	for _, a := range attrs {
		switch {
		case a.Value.Kind() == slog.KindGroup:
			total += countNestedMarkers(a.Value.Group(), mask)
		case a.Key == exhaustedKey && a.Value.String() == mask:
			total++
		}
	}
	return total
}

func exhaustionShape(calls *int) []slog.Attr {
	return []slog.Attr{
		keyedGroup("outer",
			keyedGroup("middle",
				keyedAttr("loop", slog.AnyValue(selfValuer{calls})),
				keyedAttr("after_loop", slog.StringValue("a")),
			),
			keyedAttr("after_middle", slog.StringValue("b")),
		),
		keyedAttr("top", slog.StringValue("c")),
	}
}

func TestExhaustionEmitsOneMarkerPerRecord(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, via := range []string{"Handle", "WithAttrs"} {
		var calls int
		sink := &captureHandler{}
		handler := NewHandler(sink, r)
		attrs := exhaustionShape(&calls)
		if via == "Handle" {
			record := slog.NewRecord(time.Time{}, slog.LevelInfo, "m", 0)
			record.AddAttrs(attrs...)
			if err := handler.Handle(context.Background(), record); err != nil {
				t.Fatal(err)
			}
		} else {
			handler.WithAttrs(attrs)
		}
		if n := countNestedMarkers(sink.attrs, r.Mask()); n != 1 {
			t.Errorf("%s: %d exhaustion markers, want 1: %v", via, n, sink.attrs)
		}
		if calls > maxAttrNodes+1 {
			t.Errorf("%s: %d LogValue calls", via, calls)
		}
	}
}
