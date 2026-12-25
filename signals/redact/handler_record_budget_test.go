package redact

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// fanCounter returns a group that holds two copies of itself, so the work is
// exponential in depth unless the budget stops it.
type fanCounter struct{ calls *atomic.Int64 }

func (f fanCounter) LogValue() slog.Value {
	if f.calls.Add(1) > runawayCalls {
		return slog.StringValue("runaway")
	}
	return slog.GroupValue(
		slog.Any(keyLeft, fanCounter{f.calls}),
		slog.Any(keyRight, fanCounter{f.calls}),
	)
}

type leafCounter struct{ calls *atomic.Int64 }

func (l leafCounter) LogValue() slog.Value {
	l.calls.Add(1)
	return slog.StringValue("fake-leaf")
}

func fanAttrs(n int, calls *atomic.Int64) []slog.Attr {
	attrs := make([]slog.Attr, n)
	for i := range attrs {
		attrs[i] = keyedAttr("fan"+strconv.Itoa(i), slog.AnyValue(fanCounter{calls}))
	}
	return attrs
}

func leafAttrs(n int, calls *atomic.Int64) []slog.Attr {
	attrs := make([]slog.Attr, n)
	for i := range attrs {
		attrs[i] = keyedAttr("leaf"+strconv.Itoa(i), slog.AnyValue(leafCounter{calls}))
	}
	return attrs
}

// deepGroupAttr is a group chain depth levels deep with a LogValuer leaf at
// every level.
func deepGroupAttr(depth int, calls *atomic.Int64) slog.Attr {
	attr := keyedAttr("bottom", slog.AnyValue(leafCounter{calls}))
	for range depth {
		attr = keyedAttr("level", slog.GroupValue(
			keyedAttr("leaf", slog.AnyValue(leafCounter{calls})), attr))
	}
	return attr
}

func recordAttrs(t *testing.T, h slog.Handler, attrs ...slog.Attr) {
	t.Helper()
	if err := handleSlogTestRecord(h, "message", attrs...); err != nil {
		t.Fatal(err)
	}
}

func countMarkers(attrs []slog.Attr) int {
	n := 0
	for _, a := range attrs {
		if a.Key == wantExhaustedKey && a.Value.Kind() == slog.KindString &&
			a.Value.String() == defaultMask {
			n++
		}
	}
	return n
}

// requireOneTrailingMarker wants one marker in the whole record, nested or
// not, and wants it to be the last attribute of the last group the walk reached.
func requireOneTrailingMarker(t *testing.T, attrs []slog.Attr) {
	t.Helper()
	last := attrs
	for len(last) > 0 && last[len(last)-1].Value.Kind() == slog.KindGroup {
		last = last[len(last)-1].Value.Group()
	}
	if len(last) == 0 || countNestedMarkers(attrs, defaultMask) != 1 ||
		last[len(last)-1].Key != wantExhaustedKey {
		t.Fatalf("want exactly one %q attribute at the end, got %d attributes, %d markers",
			wantExhaustedKey, len(attrs), countNestedMarkers(attrs, defaultMask))
	}
}

func TestHandlerBudgetIsPerRecord(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	sink := &captureHandler{}
	recordAttrs(t, NewHandler(sink, nil), fanAttrs(2000, &calls)...)
	if got := calls.Load(); got == 0 || got > maxAttrNodes {
		t.Fatalf(
			"%d LogValue calls for 2,000 attributes in one record, budget %d",
			got,
			maxAttrNodes,
		)
	}
	requireOneTrailingMarker(t, sink.attrs)
}

func TestHandlerBudgetBoundaryOfOneRecord(t *testing.T) {
	t.Parallel()
	for _, extra := range []int{-1, 0, 1} {
		var calls atomic.Int64
		sink := &captureHandler{}
		recordAttrs(t, NewHandler(sink, nil), leafAttrs(maxAttrNodes+extra, &calls)...)
		if got, want := calls.Load(), int64(min(maxAttrNodes+extra, maxAttrNodes)); got != want {
			t.Fatalf("extra %d: %d LogValue calls, want %d", extra, got, want)
		}
		if want := max(extra, 0); countMarkers(sink.attrs) != want {
			t.Fatalf("extra %d: %d markers, want %d", extra, countMarkers(sink.attrs), want)
		}
		if len(sink.attrs) != maxAttrNodes+extra {
			t.Fatalf("extra %d: %d attributes emitted", extra, len(sink.attrs))
		}
	}
}

func TestHandlerBudgetOfOneWithCall(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	sink := &captureHandler{}
	slog.New(NewHandler(sink, nil)).With(attrsAsAny(fanAttrs(2000, &calls))...)
	if got := calls.Load(); got == 0 || got > maxAttrNodes {
		t.Fatalf("%d LogValue calls for one With of 2,000 attributes, budget %d", got, maxAttrNodes)
	}
	requireOneTrailingMarker(t, sink.attrs)
}

func attrsAsAny(attrs []slog.Attr) []any {
	out := make([]any, len(attrs))
	for i, a := range attrs {
		out[i] = a
	}
	return out
}

func TestHandlerBudgetOfAWithChain(t *testing.T) {
	t.Parallel()
	// With a group per call the group depth ends the chain first: the call
	// after the last allowed group is the one whose attributes still run.
	wants := map[string]int{
		"without groups": maxAttrNodes,
		"with groups":    (maxGroupDepth + 1) * 200,
	}
	for name, want := range wants {
		group := name == "with groups"
		var calls atomic.Int64
		sink := &captureHandler{}
		logger := slog.New(NewHandler(sink, nil))
		for range 100 {
			logger = logger.With(attrsAsAny(leafAttrs(200, &calls))...)
			if group {
				logger = logger.WithGroup("g")
			}
		}
		if got := calls.Load(); got != int64(want) {
			t.Fatalf("%s: %d LogValue calls for 100 With calls of 200, want %d", name, got, want)
		}
		if n := countMarkers(sink.attrs); n == 0 {
			t.Fatalf("%s: the chain was cut without a %q attribute", name, wantExhaustedKey)
		}
	}
}

func TestHandlerBudgetOfAFanWithChain(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	logger := slog.New(NewHandler(&captureHandler{}, nil))
	for range 100 {
		logger = logger.With(attrsAsAny(fanAttrs(20, &calls))...)
	}
	if got := calls.Load(); got == 0 || got > maxAttrNodes {
		t.Fatalf("%d LogValue calls for a chain of 100 With calls, budget %d", got, maxAttrNodes)
	}
}

func TestHandlerRecordKeepsItsBudgetAfterAWithChain(t *testing.T) {
	t.Parallel()
	var withCalls, recordCalls atomic.Int64
	sink := &captureHandler{}
	logger := slog.New(NewHandler(sink, nil))
	for range 100 {
		logger = logger.With(attrsAsAny(leafAttrs(200, &withCalls))...)
	}
	before := len(sink.attrs)
	logger.Info("message", attrsAsAny(leafAttrs(maxAttrNodes+1, &recordCalls))...)
	if got := recordCalls.Load(); got != maxAttrNodes {
		t.Fatalf(
			"record got %d LogValue calls after a spent With chain, want %d",
			got,
			maxAttrNodes,
		)
	}
	requireOneTrailingMarker(t, sink.attrs[before:])
}

func TestHandlerBudgetResetsForEachRecord(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	sink := &captureHandler{}
	h := NewHandler(sink, nil)
	for i := range 3 {
		calls.Store(0)
		sink.attrs = nil
		recordAttrs(t, h, leafAttrs(maxAttrNodes+10, &calls)...)
		if got := calls.Load(); got != maxAttrNodes {
			t.Fatalf("record %d: %d LogValue calls, want %d", i, got, maxAttrNodes)
		}
		requireOneTrailingMarker(t, sink.attrs)
	}
}

func TestHandlerBudgetCoversDeepGroups(t *testing.T) {
	t.Parallel()
	for _, viaWith := range []bool{false, true} {
		var calls atomic.Int64
		sink := &captureHandler{}
		attrs := make([]slog.Attr, 2000)
		for i := range attrs {
			attrs[i] = deepGroupAttr(100, &calls)
		}
		if viaWith {
			slog.New(NewHandler(sink, nil)).With(attrsAsAny(attrs)...)
		} else {
			recordAttrs(t, NewHandler(sink, nil), attrs...)
		}
		if got := calls.Load(); got == 0 || got > maxAttrNodes {
			t.Fatalf(
				"with=%v: %d LogValue calls through deep groups, budget %d",
				viaWith,
				got,
				maxAttrNodes,
			)
		}
		requireOneTrailingMarker(t, sink.attrs)
	}
}

func TestHandlerBudgetKeepsRegisteredValuesMasked(t *testing.T) {
	t.Parallel()
	registered := "registered-fake-0002"
	r := New(Options{Values: []string{registered}})
	for _, viaWith := range []bool{false, true} {
		var calls atomic.Int64
		sink := &captureHandler{}
		attrs := append(leafAttrs(maxAttrNodes-1, &calls),
			keyedAttr("kept", slog.StringValue("x"+registered)),
			keyedAttr("late", slog.StringValue(registered)),
			keyedAttr("latekey"+registered, slog.StringValue("v")),
		)
		attrs = append([]slog.Attr{keyedAttr("first", slog.StringValue(registered))}, attrs...)
		if viaWith {
			slog.New(NewHandler(sink, r)).With(attrsAsAny(attrs)...)
		} else {
			recordAttrs(t, NewHandler(sink, r), attrs...)
		}
		if out := fmt.Sprint(sink.attrs); strings.Contains(out, registered) {
			t.Fatalf("with=%v: a registered value survived in the emitted attributes", viaWith)
		}
		requireOneTrailingMarker(t, sink.attrs)
		if sink.attrs[0].Value.String() != defaultMask {
			t.Fatalf("with=%v: first attribute is %v, want the mask", viaWith, sink.attrs[0])
		}
	}
}
