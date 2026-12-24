package redact

import (
	"bytes"
	"log/slog"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
)

// callSlack is the calls past the budget a test accepts: the step that finds
// the budget empty.
const callSlack = 2

// chainValuer resolves to another chainValuer until depth runs out, as slog
// allows up to 100 steps for one value.
type chainValuer struct {
	depth int
	calls *atomic.Int64
}

func (c chainValuer) LogValue() slog.Value {
	if c.calls.Add(1) > runawayCalls {
		return slog.StringValue("runaway")
	}
	if c.depth == 0 {
		return slog.StringValue("fake-chain-leaf")
	}
	return slog.AnyValue(chainValuer{c.depth - 1, c.calls})
}

func chainAttrs(n, depth int, calls *atomic.Int64) []slog.Attr {
	attrs := make([]slog.Attr, n)
	for i := range attrs {
		attrs[i] = keyedAttr("chain"+strconv.Itoa(i), slog.AnyValue(chainValuer{depth, calls}))
	}
	return attrs
}

func TestHandlerChargesEveryResolveStep(t *testing.T) {
	t.Parallel()
	for _, depth := range []int{1, 10, 99} {
		var calls atomic.Int64
		recordAttrs(
			t,
			NewHandler(&captureHandler{}, nil),
			chainAttrs(maxAttrNodes, depth, &calls)...)
		if got := calls.Load(); got > maxAttrNodes+callSlack {
			t.Fatalf(
				"depth %d: %d LogValue calls in one record, budget %d",
				depth,
				got,
				maxAttrNodes,
			)
		}
	}
}

func TestHandlerChargesResolveStepsOfAWithCall(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	sink := &captureHandler{}
	slog.New(NewHandler(sink, nil)).With(attrsAsAny(chainAttrs(maxAttrNodes, 50, &calls))...)
	if got := calls.Load(); got > maxAttrNodes+callSlack {
		t.Fatalf("%d LogValue calls in one With, budget %d", got, maxAttrNodes)
	}
	requireOneTrailingMarker(t, sink.attrs)
}

func TestHandlerResolveKeepsTheFinalValue(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	sink := &captureHandler{}
	recordAttrs(t, NewHandler(sink, nil), chainAttrs(1, 50, &calls)...)
	if len(sink.attrs) != 1 || sink.attrs[0].Value.String() != "fake-chain-leaf" ||
		calls.Load() != 51 {
		t.Fatalf("got %v after %d calls", sink.attrs, calls.Load())
	}
}

type panicValuer struct{}

func (panicValuer) LogValue() slog.Value { panic("fake-panic-secret") }

func TestHandlerSurvivesAPanickingLogValuer(t *testing.T) {
	t.Parallel()
	sink := &captureHandler{}
	recordAttrs(t, NewHandler(sink, nil), keyedAttr("p", slog.AnyValue(panicValuer{})))
	if len(sink.attrs) != 1 || strings.Contains(sink.attrs[0].Value.String(), "fake-panic-secret") {
		t.Fatalf("got %v", sink.attrs)
	}
}

// countingHandler counts what the handler forwards.
type countingHandler struct {
	captureHandler
	attrCalls, groupCalls *atomic.Int64
}

func (h *countingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.attrCalls.Add(1)
	h.attrs = append(h.attrs, attrs...)
	return h
}

func (h *countingHandler) WithGroup(string) slog.Handler {
	h.groupCalls.Add(1)
	return h
}

func TestWithGroupIsBoundedAndFailsClosedToOneMarker(t *testing.T) {
	t.Parallel()
	var attrCalls, groupCalls atomic.Int64
	sink := &countingHandler{attrCalls: &attrCalls, groupCalls: &groupCalls}
	logger := slog.New(NewHandler(sink, nil))
	for range 4 * maxGroupDepth {
		logger = logger.WithGroup("g")
	}
	if got := groupCalls.Load(); got != maxGroupDepth {
		t.Fatalf("%d groups forwarded, want %d", got, maxGroupDepth)
	}
	if got := attrCalls.Load(); got != 1 || countMarkers(sink.attrs) != 1 {
		t.Fatalf(
			"%d With calls forwarded, %d markers, want one marker once",
			got,
			countMarkers(sink.attrs),
		)
	}
}

func TestWithAfterExhaustionForwardsNothing(t *testing.T) {
	t.Parallel()
	var attrCalls, groupCalls atomic.Int64
	var calls atomic.Int64
	sink := &countingHandler{attrCalls: &attrCalls, groupCalls: &groupCalls}
	logger := slog.New(NewHandler(sink, nil)).With(attrsAsAny(leafAttrs(maxAttrNodes+5, &calls))...)
	forwarded := attrCalls.Load()
	for range 100 {
		logger = logger.With(slog.String(keyNote, "v")).WithGroup("g")
	}
	if attrCalls.Load() != forwarded || groupCalls.Load() != 0 || countMarkers(sink.attrs) != 1 {
		t.Fatalf("forwarded %d more With calls, %d groups, %d markers",
			attrCalls.Load()-forwarded, groupCalls.Load(), countMarkers(sink.attrs))
	}
}

func TestWithSiblingsKeepTheirOwnBudget(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	sink := &captureHandler{}
	parent := slog.New(NewHandler(sink, nil)).With(attrsAsAny(leafAttrs(8000, &calls))...)
	before := calls.Load()
	for range 3 {
		parent.With(attrsAsAny(leafAttrs(8000, &calls))...)
	}
	if got := calls.Load() - before; got > 3*(maxAttrNodes-8000)+callSlack {
		t.Fatalf("siblings made %d calls, each may spend the %d left", got, maxAttrNodes-8000)
	}
}

// TotalAlloc is process wide, so the allocation tests run serially.
//
//nolint:paralleltest // allocation counters are per process
func TestGroupWalkAllocationsStayBounded(t *testing.T) {
	t.Run("inline depth", checkGroupWalkAllocationsStayBounded)
	t.Run("derived count", checkWithGroupAllocations)
}

func checkWithGroupAllocations(t *testing.T) {
	t.Helper()
	sizes := []int{1024, 4096, 16384}
	used := make([]uint64, len(sizes))
	for i, size := range sizes {
		used[i] = allocatedBy(func() {
			var out bytes.Buffer
			logger := slog.New(NewHandler(slog.NewJSONHandler(&out, nil), nil))
			for range size {
				logger = logger.WithGroup("g")
			}
			logger.Info("m", slog.String(keyNote, "v"))
		})
	}
	if used[2] > 2*used[0]+(1<<20) {
		t.Fatalf("allocation grew with the group count: %v bytes for %v groups", used, sizes)
	}
}

//nolint:paralleltest // allocation counters are per process
func TestWithAttrsOutputIsSizedByTheRemainingBudget(t *testing.T) {
	attrs := make([]slog.Attr, 1<<20)
	for i := range attrs {
		attrs[i] = slog.Int(keyNote, i)
	}
	used := allocatedBy(func() { NewHandler(&captureHandler{}, nil).WithAttrs(attrs) })
	if used > 16<<20 {
		t.Fatalf("one exhausted With of %d attributes allocated %d bytes", len(attrs), used)
	}
}

func TestWithGroupSpendsTheChainBudget(t *testing.T) {
	t.Parallel()
	var calls atomic.Int64
	logger := slog.New(NewHandler(&captureHandler{}, nil)).
		With(attrsAsAny(leafAttrs(maxAttrNodes-100, &calls))...)
	for range maxGroupDepth {
		logger = logger.WithGroup("g")
	}
	calls.Store(0)
	logger.With(attrsAsAny(leafAttrs(1000, &calls))...)
	if got, want := calls.Load(), int64(100-maxGroupDepth); got != want {
		t.Fatalf("%d LogValue calls after %d groups, want %d", got, maxGroupDepth, want)
	}
}
