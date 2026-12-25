package redact

import (
	"log/slog"
	"strconv"
	"testing"
)

// wantExhaustedKey is written out, not taken from the code, so renaming the key
// in the handler fails these tests.
const wantExhaustedKey = "redacted"

type countingValuer struct{ calls *int }

func (c countingValuer) LogValue() slog.Value {
	*c.calls++
	return slog.StringValue("fake-leaf")
}

type groupValuer struct {
	calls *int
	attrs []slog.Attr
}

func (g groupValuer) LogValue() slog.Value {
	*g.calls++
	return slog.GroupValue(g.attrs...)
}

func countingLeaves(n int, calls *int) []slog.Attr {
	attrs := make([]slog.Attr, n)
	for i := range attrs {
		attrs[i] = keyedAttr("leaf"+strconv.Itoa(i), slog.AnyValue(countingValuer{calls}))
	}
	return attrs
}

func handledAttrs(t *testing.T, attr slog.Attr, viaWith bool) []slog.Attr {
	t.Helper()
	sink := &captureHandler{}
	logger := slog.New(NewHandler(sink, nil))
	if viaWith {
		logger.With(attr).Info("message")
	} else {
		logger.Info("message", attr)
	}
	if len(sink.attrs) != 1 {
		t.Fatalf("got %d attributes", len(sink.attrs))
	}
	return sink.attrs
}

func checkBudgetRemainder(t *testing.T, group []slog.Attr, resolved int) {
	t.Helper()
	if len(group) != resolved+1 {
		t.Fatalf("group has %d attributes, want %d resolved and one mask", len(group), resolved)
	}
	last := group[len(group)-1]
	if last.Key != wantExhaustedKey || last.Value.Kind() != slog.KindString ||
		last.Value.String() != defaultMask {
		t.Fatalf("remainder is %v, want one mask value", last)
	}
	if group[0].Value.String() != "fake-leaf" {
		t.Fatalf("first leaf is %v", group[0])
	}
}

func TestHandlerBudgetStopsLogValuersInOneGroup(t *testing.T) {
	t.Parallel()
	for _, viaWith := range []bool{false, true} {
		calls := 0
		attr := keyedAttr("g", slog.GroupValue(countingLeaves(maxAttrNodes+5, &calls)...))
		attrs := handledAttrs(t, attr, viaWith)
		if calls != maxAttrNodes-1 {
			t.Fatalf(
				"with=%v: %d LogValue calls, want %d (the group is one node)",
				viaWith,
				calls,
				maxAttrNodes-1,
			)
		}
		checkBudgetRemainder(t, attrs[0].Value.Group(), maxAttrNodes-1)
	}
}

func TestHandlerBudgetCoversNestedGroups(t *testing.T) {
	t.Parallel()
	const groups, leaves = 100, 400
	calls := 0
	children := make([]slog.Attr, groups)
	for i := range children {
		children[i] = keyedAttr(
			"sub"+strconv.Itoa(i),
			slog.GroupValue(countingLeaves(leaves, &calls)...),
		)
	}
	attrs := handledAttrs(t, keyedAttr("top", slog.GroupValue(children...)), false)
	// One node for the top group, 40 whole subgroups of 1+400 nodes, then a
	// subgroup that gets its own node and 342 leaves before the budget ends.
	if want := 40*leaves + 342; calls != want {
		t.Fatalf("%d LogValue calls, want %d", calls, want)
	}
	top := attrs[0].Value.Group()
	if len(top) != 41 || countNestedMarkers(attrs, defaultMask) != 1 {
		t.Fatalf("top group has %d attributes, want 41 subgroups and one mask inside the last",
			len(top))
	}
	checkBudgetRemainder(t, top[40].Value.Group(), 342)
}

func TestHandlerBudgetCoversALogValuerThatReturnsAGroup(t *testing.T) {
	t.Parallel()
	calls := 0
	valuer := groupValuer{calls: &calls, attrs: countingLeaves(maxAttrNodes+5, &calls)}
	attrs := handledAttrs(t, keyedAttr("value", slog.AnyValue(valuer)), false)
	if calls != maxAttrNodes {
		t.Fatalf(
			"%d LogValue calls, want %d (one for the valuer, the rest for leaves)",
			calls,
			maxAttrNodes,
		)
	}
	checkBudgetRemainder(t, attrs[0].Value.Group(), maxAttrNodes-1)
}

func TestHandlerBudgetCoversAValuerOfValuers(t *testing.T) {
	t.Parallel()
	calls := 0
	inner := make([]slog.Attr, 2000)
	for i := range inner {
		inner[i] = keyedAttr("v"+strconv.Itoa(i),
			slog.AnyValue(groupValuer{calls: &calls, attrs: countingLeaves(10, &calls)}))
	}
	handledAttrs(
		t,
		keyedAttr("value", slog.AnyValue(groupValuer{calls: &calls, attrs: inner})),
		false,
	)
	if calls > maxAttrNodes {
		t.Fatalf("%d LogValue calls, budget is %d", calls, maxAttrNodes)
	}
}
