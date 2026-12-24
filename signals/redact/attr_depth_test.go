package redact

import (
	"context"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
)

const (
	plainLeaf   = "plain-leaf"
	loopKey     = "loop"
	chainKey    = "g"
	leafKey     = "leaf"
	keySelf     = "self"
	keyLeft     = "a"
	keyRight    = "b"
	keyCounter  = "count"
	keyRequest2 = "req"
	nameHandler = "handler"
)

// runawayCalls ends a LogValuer that the budget failed to bound, so a broken
// bound fails an assertion instead of running for ever.
const runawayCalls = 1 << 22

// selfGroup resolves to a group that holds itself, so every level is new.
type selfGroup struct{ calls *atomic.Int64 }

func (g selfGroup) LogValue() slog.Value {
	if g.calls.Add(1) > runawayCalls {
		return slog.StringValue("runaway")
	}
	return slog.GroupValue(slog.Any(keySelf, selfGroup{g.calls}))
}

type captureHandler struct{ attrs []slog.Attr }

func (*captureHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *captureHandler) Handle(_ context.Context, record slog.Record) error {
	record.Attrs(func(a slog.Attr) bool {
		h.attrs = append(h.attrs, a)
		return true
	})
	return nil
}

func (h *captureHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	h.attrs = append(h.attrs, attrs...)
	return h
}

func (h *captureHandler) WithGroup(string) slog.Handler { return h }

// keyedAttr sets the key after construction, since the key under test is data.
func keyedAttr(key string, value slog.Value) slog.Attr {
	attr := slog.Attr{Value: value}
	attr.Key = key
	return attr
}

func keyedGroup(key string, attrs ...slog.Attr) slog.Attr {
	attr := slog.Group(keyNote, attrsToAny(attrs)...)
	attr.Key = key
	return attr
}

func attrsToAny(attrs []slog.Attr) []any {
	out := make([]any, len(attrs))
	for i, attr := range attrs {
		out[i] = attr
	}
	return out
}

// groupChain builds groups nested count deep with one leaf in the innermost.
func groupChain(count int) slog.Attr {
	value := slog.StringValue(plainLeaf)
	key := leafKey
	for range count {
		value = slog.GroupValue(keyedAttr(key, value))
		key = chainKey
	}
	return keyedAttr(chainKey, value)
}

// chainEnd follows the first attribute of each group and returns the number
// of groups passed and the value reached.
func chainEnd(value slog.Value) (int, slog.Value) {
	depth := 0
	for value.Kind() == slog.KindGroup {
		attrs := value.Group()
		if len(attrs) == 0 {
			break
		}
		value = attrs[0].Value
		depth++
	}
	return depth, value
}

func handleAttr(t *testing.T, r *Redactor, attr slog.Attr) slog.Attr {
	t.Helper()
	return handleAttrUnder(t, r, nil, attr)
}

func handleAttrUnder(t *testing.T, r *Redactor, groups []string, attr slog.Attr) slog.Attr {
	t.Helper()
	sink := &captureHandler{}
	handler := NewHandler(sink, r)
	for _, group := range groups {
		handler = handler.WithGroup(group)
	}
	if err := handleSlogTestRecord(handler, "msg", attr); err != nil {
		t.Fatal(err)
	}
	if len(sink.attrs) != 1 {
		t.Fatalf("got %d attributes, want 1", len(sink.attrs))
	}
	return sink.attrs[0]
}

func attrPaths(t *testing.T, r *Redactor) map[string]func(slog.Attr) slog.Attr {
	t.Helper()
	return map[string]func(slog.Attr) slog.Attr{
		nameHandler: func(a slog.Attr) slog.Attr { return handleAttr(t, r, a) },
	}
}

func TestCyclicLogValuerIsMasked(t *testing.T) {
	t.Parallel()
	for name, call := range attrPaths(t, New(Options{})) {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var calls atomic.Int64
			got := call(slog.Any(loopKey, selfGroup{&calls}))
			if n := calls.Load(); n > maxValueDepth+2 {
				t.Fatalf("%d LogValue calls for a cycle, depth limit %d", n, maxValueDepth)
			}
			depth, leaf := chainEnd(got.Value)
			if leaf.Kind() != slog.KindString || leaf.String() != defaultMask {
				t.Fatalf("cycle ended in %v, want the mask", leaf)
			}
			if depth != maxValueDepth {
				t.Fatalf("cycle was walked %d groups deep, want %d", depth, maxValueDepth)
			}
		})
	}
}

func TestBranchingLogValuerIsBounded(t *testing.T) {
	t.Parallel()
	for name, call := range attrPaths(t, New(Options{})) {
		var calls atomic.Int64
		call(slog.Any(loopKey, fanCounter{&calls}))
		if n := calls.Load(); n == 0 || n > maxAttrNodes {
			t.Errorf(
				"%s: %d LogValue calls for a branching LogValuer, budget %d",
				name,
				n,
				maxAttrNodes,
			)
		}
	}
}

func TestGroupDepthBoundary(t *testing.T) {
	t.Parallel()
	tests := []struct {
		groups int
		want   string
	}{
		{1, plainLeaf},
		{maxValueDepth - 1, plainLeaf},
		{maxValueDepth, plainLeaf},
		{maxValueDepth + 1, defaultMask},
		{16000, defaultMask},
	}
	for _, test := range tests {
		attr := groupChain(test.groups)
		for name, call := range attrPaths(t, New(Options{})) {
			got := call(attr)
			depth, leaf := chainEnd(got.Value)
			if leaf.String() != test.want {
				t.Errorf("%s with %d groups: leaf = %q (depth %d), want %q",
					name, test.groups, leaf.String(), depth, test.want)
			}
		}
	}
}

func checkGroupWalkAllocationsStayBounded(t *testing.T) {
	t.Helper()
	shallow, deep := groupChain(maxValueDepth+1), groupChain(16000)
	for name, call := range attrPaths(t, New(Options{})) {
		small := attrAllocationCount(call, shallow)
		large := attrAllocationCount(call, deep)
		t.Logf(
			"%s: %d allocations at depth %d, %d at depth 16000",
			name,
			small,
			maxValueDepth+1,
			large,
		)
		if large > small+10 {
			t.Errorf("%s: %v allocations at depth 16000, %v at depth %d",
				name, large, small, maxValueDepth+1)
		}
	}
}

func attrAllocationCount(call func(slog.Attr) slog.Attr, attr slog.Attr) int64 {
	result := testing.Benchmark(func(b *testing.B) {
		b.Helper()
		for b.Loop() {
			call(attr)
		}
	})
	return result.AllocsPerOp()
}

func TestCredentialGroupMasksDeepChain(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	attr := groupChain(maxValueDepth)
	attr.Key = keyPassword
	got := handleAttr(t, r, attr)
	if _, leaf := chainEnd(got.Value); leaf.String() != defaultMask {
		t.Fatalf("handler credential group leaf = %v", leaf)
	}
}

func TestHandlerMasksAttributesUnderCredentialGroups(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	got := handleAttrUnder(t, r, []string{"outer", keyPassword}, slog.String(keyUser, plainLeaf))
	if got.Value.String() != defaultMask {
		t.Fatalf("attribute under a credential group = %v", got.Value)
	}
	got = handleAttrUnder(t, r, []string{"outer"}, slog.String(keyUser, plainLeaf))
	if got.Value.String() != plainLeaf {
		t.Fatalf("attribute under a plain group = %v", got.Value)
	}
}

func TestAttrKeysAreRedactedLikeValues(t *testing.T) {
	t.Parallel()
	keys := map[string]string{
		"Authorization: Bearer tokfake0001":          "tokfake0001",
		"https://user:fakepass0001@example.com/path": "fakepass0001",
	}
	for name, call := range attrPaths(t, New(Options{})) {
		for key, secret := range keys {
			for _, attr := range []slog.Attr{
				keyedAttr(key, slog.StringValue("value")),
				keyedGroup(key, slog.String(keyNote, "value")),
			} {
				got := call(attr)
				if strings.Contains(got.Key, secret) || got.Key == key {
					t.Errorf("%s kept %q in key %q", name, secret, got.Key)
				}
			}
		}
	}
}

func TestAttrKeysKeepShapeAndPlainNames(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	got := handleAttr(t, r, slog.Int(keyCounter, 3))
	if got.Key != keyCounter || got.Value.Int64() != 3 {
		t.Fatalf("plain attribute changed: %v", got)
	}
	got = handleAttr(t, r, slog.Group(keyRequest2, slog.String(keyPath, itemsPath)))
	attrs := got.Value.Group()
	if got.Key != keyRequest2 || len(attrs) != 1 || attrs[0].Key != keyPath ||
		attrs[0].Value.String() != itemsPath {
		t.Fatalf("group changed shape: %v", got)
	}
}

func TestOversizedAttrKeyIsBounded(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("k", 4*maxValueBytes)
	for name, call := range attrPaths(t, New(Options{})) {
		for kind, attr := range map[string]slog.Attr{
			"leaf attr":  keyedAttr(long, slog.StringValue("v")),
			"group attr": keyedGroup(long, slog.String(keyNote, "v")),
		} {
			if got := call(attr); len(got.Key) >= len(long)/2 {
				t.Errorf("%s %s: key kept %d of %d bytes", name, kind, len(got.Key), len(long))
			}
		}
	}
}

func TestOversizedAttrKeyDoesNotLeakRegisteredValue(t *testing.T) {
	t.Parallel()
	registered := "registered-fake-0001"
	long := strings.Repeat("k", 4*maxValueBytes) + registered
	for name, call := range attrPaths(t, New(Options{Values: []string{registered}})) {
		got := call(keyedAttr(long, slog.StringValue("v")))
		if strings.Contains(got.Key, registered) {
			t.Errorf("%s kept the registered value in the key", name)
		}
	}
}
