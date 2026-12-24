package redact

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

const (
	sinkOverflowName = "[truncated 65537 bytes]"
	sinkGroupKey     = "scope"
	sinkMessageKey   = "msg"
	sinkSourceKey    = "source"
	sinkNaturalValue = "original-name-value"
	sinkLongKeyValue = "oversized-name-value"
	sinkInline       = "inline-group"
	sinkTooDeep      = "group-depth"
	sinkClockKey     = "clock"
	sinkTooWide      = "name-size"
	sinkNoNodes      = "node-budget"
	sinkSpent        = "spent"
)

func TestSlogPreservesNaturalNamesAcrossAliases(t *testing.T) {
	t.Parallel()
	natural := keyedAttr(sinkOverflowName, slog.StringValue(sinkNaturalValue))
	oversized := keyedAttr(
		strings.Repeat("q", maxValueBytes+1),
		slog.StringValue(sinkLongKeyValue),
	)
	for _, variant := range []string{"flat", sinkInline, "bound-natural", "bound-generated"} {
		t.Run(variant, func(t *testing.T) {
			t.Parallel()
			got := slogAliasObject(t, variant, natural, oversized)
			if got[sinkOverflowName] != sinkNaturalValue ||
				got[sinkOverflowName+"_1"] != defaultMask {
				t.Error("natural member and generated alias did not retain their distinct values")
			}
		})
	}
}

func slogAliasObject(t *testing.T, variant string, natural, oversized slog.Attr) map[string]any {
	t.Helper()
	var out bytes.Buffer
	h := NewHandler(slog.NewJSONHandler(&out, nil), nil)
	attrs := []slog.Attr{natural, oversized}
	switch variant {
	case sinkInline:
		attrs = []slog.Attr{keyedGroup(sinkGroupKey, attrs...)}
	case "bound-natural":
		h, attrs = h.WithAttrs(attrs[:1]), attrs[1:]
	case "bound-generated":
		h, attrs = h.WithAttrs(attrs[1:]), attrs[:1]
	}
	logSlogParityRecord(t, h, "alias check", attrs)
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if variant == sinkInline {
		group, ok := got[sinkGroupKey].(map[string]any)
		if !ok {
			t.Fatal("missing inline group")
		}
		return group
	}
	return got
}

func TestSlogTextPreservesNaturalDottedKeys(t *testing.T) {
	t.Parallel()
	var out bytes.Buffer
	handler := NewHandler(slog.NewTextHandler(&out, nil), nil)
	full := sinkGroupKey + "." + sinkOverflowName
	oversized := keyedAttr(strings.Repeat("q", maxValueBytes+1), slog.StringValue(sinkLongKeyValue))
	handler = handler.WithAttrs([]slog.Attr{keyedGroup(sinkGroupKey, oversized)})
	logSlogParityRecord(
		t,
		handler,
		"alias check",
		[]slog.Attr{keyedAttr(full, slog.StringValue(sinkNaturalValue))},
	)
	got := out.String()
	if !strings.Contains(got, strconv.Quote(full)+"="+sinkNaturalValue) ||
		!strings.Contains(got, strconv.Quote(full+"_1")+"="+defaultMask) {
		t.Errorf("stock text renamed a natural path or reused it for a generated alias: %q", got)
	}
}

func TestSlogActualSinkOutputCutoffs(t *testing.T) {
	t.Parallel()
	for format, factory := range slogHandlerFactories() {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			for _, prefix := range []string{"", " ", "=", `"`} {
				for _, size := range []int{10927, maxValueBytes - 1, maxValueBytes, maxValueBytes + 1} {
					t.Run(fmt.Sprintf("%q/%d", prefix, size), func(t *testing.T) {
						assertSlogSinkCutoff(
							t,
							factory,
							slogCutoffCase{format: format, prefix: prefix, size: size},
						)
					})
				}
			}
		})
	}
}

func slogCutoffText(format, prefix string, size int) string {
	const quotes = 2
	if format == jsonFormat || prefix != "" {
		size -= quotes
	}
	if prefix == `"` {
		size--
	}
	return prefix + strings.Repeat("<", size-len(prefix))
}

type slogCutoffCase struct {
	format string
	prefix string
	size   int
}

func assertSlogSinkCutoff(t *testing.T, factory slogHandlerFactory, c slogCutoffCase) {
	t.Helper()
	in := slogSinkInput{attr: slog.String(keyDetail, slogCutoffText(c.format, c.prefix, c.size))}
	baseline := slogSinkField(t, factory, false, in)
	want := slogEncodedField(t, c.format, keyDetail, baseline)
	if len(want) != c.size {
		t.Fatalf("stock sink emitted %d bytes, want %d", len(want), c.size)
	}
	output := slogSinkField(t, factory, true, in)
	actual := slogEncodedField(t, c.format, keyDetail, output)
	if c.size > maxValueBytes {
		if !strings.Contains(actual, "[truncated ") || len(actual) > maxValueBytes {
			t.Errorf("size %d: expected a bounded truncation marker", c.size)
		}
		return
	}
	if actual != want {
		t.Errorf("size %d fits the real sink but was emitted as %d bytes", c.size, len(actual))
	}
}

func TestSlogMessageRealSinkBoundaries(t *testing.T) {
	t.Parallel()
	for format, factory := range slogHandlerFactories() {
		for _, size := range []int{maxValueBytes - 1, maxValueBytes, maxValueBytes + 1} {
			in := slogSinkInput{message: slogCutoffText(format, "", size)}
			wire := slogEncodedField(
				t,
				format,
				sinkMessageKey,
				slogSinkField(t, factory, false, in),
			)
			got := slogEncodedField(t, format, sinkMessageKey, slogSinkField(t, factory, true, in))
			if len(wire) != size || len(got) > maxValueBytes ||
				(size <= maxValueBytes && got != wire) {
				t.Errorf(
					"%s message price %d: bare %d bytes, wrapped %d",
					format,
					size,
					len(wire),
					len(got),
				)
			}
		}
	}
}

func TestSlogTextGuardsFlattenedKeyAndFixedTime(t *testing.T) {
	t.Parallel()
	const (
		combined = "outer.inner.detail"
		timeWire = "2025-01-02T03:04:05.123Z"
	)
	var out bytes.Buffer
	r := New(Options{Values: []string{combined, timeWire}})
	h := NewHandler(slog.NewTextHandler(&out, nil), r).WithGroup("outer")
	clock := time.Date(2025, 1, 2, 3, 4, 5, 123456789, time.UTC)
	logSlogParityRecord(t, h, "guard", []slog.Attr{
		keyedGroup("inner", slog.String(keyDetail, "omit-me"), slog.String(keyNote, "keep-me")),
		slog.Time(sinkClockKey, clock),
	})
	if got := out.String(); r.ContainsValue(got) ||
		!strings.Contains(got, "outer.inner.note=keep-me") {
		t.Errorf("stock text key/time guard lost sibling or matched registered form: %q", got)
	}
}

type slogSinkInput struct {
	attr    slog.Attr
	message string
}

func slogSinkField(
	t *testing.T,
	factory slogHandlerFactory,
	wrapped bool,
	in slogSinkInput,
) string {
	t.Helper()
	var out bytes.Buffer
	h := factory(&out, nil)
	if wrapped {
		h = NewHandler(h, nil)
	}
	logSlogParityRecord(t, h, in.message, []slog.Attr{in.attr})
	return out.String()
}

func slogEncodedField(t *testing.T, format, key, output string) string {
	t.Helper()
	if format == jsonFormat {
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(output), &fields); err != nil {
			t.Fatal(err)
		}
		return string(fields[key])
	}
	_, value, ok := strings.Cut(strings.TrimSuffix(output, "\n"), " "+key+"=")
	if !ok {
		t.Fatal("missing text field")
	}
	return value
}

func TestSlogMessageChecksSinkEncoding(t *testing.T) {
	t.Parallel()
	for format, factory := range slogHandlerFactories() {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			assertSlogMessageEncodingGuard(t, format, factory)
		})
	}
}

func assertSlogMessageEncodingGuard(t *testing.T, format string, factory slogHandlerFactory) {
	t.Helper()
	input := "message guard \b tail"
	if format == "text" {
		input = "message guard = tail"
	}
	unwrapped := slogSinkField(t, factory, false, slogSinkInput{message: input})
	encoded := slogEncodedField(t, format, sinkMessageKey, unwrapped)
	_, suffix, found := strings.Cut(encoded, "guard ")
	if !found || !strings.HasSuffix(suffix, `"`) {
		t.Fatalf("stock message not quoted: %q", encoded)
	}
	r := New(Options{Values: []string{suffix}})
	if r.ContainsValue(input) || r.Redact(input) != input {
		t.Fatalf(
			"fixture does not isolate %q: raw match=%t, Redact=%q",
			suffix,
			r.ContainsValue(input),
			r.Redact(input),
		)
	}
	var out bytes.Buffer
	logSlogParityRecord(t, NewHandler(factory(&out, nil), r), input, nil)
	if r.ContainsValue(slogEncodedField(t, format, sinkMessageKey, out.String())) {
		t.Error("guard forwarded a registered encoded message")
	}
}

func TestSlogMessageUsesSafeRawFallback(t *testing.T) {
	t.Parallel()
	r := New(
		Options{Mask: slogUnsafeConfigMask, Values: []string{valueFixture, slogUnsafeConfigMask}},
	)
	if r.Redact(valueFixture) != slogUnsafeConfigMask {
		t.Fatal("fixture does not produce an unsafe Redact result")
	}
	got := slogParityJSON(t, r, valueFixture, slog.String(slogSiblingKey, slogSiblingValue))
	if got[sinkMessageKey] != defaultMask || got[slogSiblingKey] != slogSiblingValue {
		t.Error("unsafe message was forwarded or an unrelated sibling was lost")
	}
}

func TestSlogStockSourceUsesRuntimeMetadata(t *testing.T) {
	t.Parallel()
	var pc [1]uintptr
	if runtime.Callers(1, pc[:]) != len(pc) {
		t.Fatal("runtime did not report this test's caller")
	}
	for _, address := range []uintptr{pc[0], 123456789} {
		assertSlogStockSource(t, address)
	}
}

func assertSlogStockSource(t *testing.T, address uintptr) {
	t.Helper()
	var out bytes.Buffer
	next := slog.NewJSONHandler(&out, &slog.HandlerOptions{AddSource: true})
	record := slog.NewRecord(time.Time{}, slog.LevelInfo, "source check", address)
	if err := NewHandler(next, nil).Handle(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	var got map[string]json.RawMessage
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	source, want := decodeSlogStockSource(t, got[sinkSourceKey]), record.Source()
	if want != nil && *want == (slog.Source{}) {
		want = nil
	}
	if !reflect.DeepEqual(source, want) {
		t.Errorf("stock source = %+v, runtime source = %+v", source, want)
	}
}

func decodeSlogStockSource(t *testing.T, encoded json.RawMessage) *slog.Source {
	t.Helper()
	if encoded == nil {
		return nil
	}
	var source slog.Source
	if err := json.Unmarshal(encoded, &source); err != nil {
		t.Fatal(err)
	}
	return &source
}

func TestSlogRefusedWithGroupKeepsCredentialSensitivity(t *testing.T) {
	t.Parallel()
	for _, refusal := range []string{sinkTooDeep, sinkNoNodes, sinkSpent, sinkTooWide} {
		t.Run(refusal, func(t *testing.T) {
			t.Parallel()
			sink := &captureHandler{}
			handler, name := refusedSlogGroup(t, NewHandler(sink, nil), refusal)
			logSlogParityRecord(t, handler.WithGroup(name), "refused group",
				[]slog.Attr{slog.String(keyUser, sinkNaturalValue)})
			for _, attr := range sink.attrs {
				if attr.Value.String() == sinkNaturalValue {
					t.Error("refused credential group exposed its descendant")
				}
			}
		})
	}
}

func refusedSlogGroup(t *testing.T, h slog.Handler, refusal string) (slog.Handler, string) {
	t.Helper()
	switch refusal {
	case sinkTooDeep:
		for range maxGroupDepth {
			h = h.WithGroup(sinkGroupKey)
		}
	case sinkNoNodes, sinkSpent:
		count := maxAttrNodes
		if refusal == sinkSpent {
			count++
		}
		attrs := make([]slog.Attr, count)
		for i := range attrs {
			attrs[i] = slog.String(keyUser, "budget-padding")
		}
		h = h.WithAttrs(attrs)
	case sinkTooWide:
		return h, strings.Repeat("Q", maxValueBytes) + keyPassword
	default:
		t.Fatal("unknown group refusal")
	}
	return h, keyPassword
}

func TestSlogRefusedInlineGroupFailsClosed(t *testing.T) {
	t.Parallel()
	for _, refusal := range []string{sinkTooDeep, sinkNoNodes, sinkTooWide} {
		t.Run(refusal, func(t *testing.T) {
			t.Parallel()
			var calls int
			group := keyedGroup(keyPassword, slog.Any(keyUser, countingValuer{calls: &calls}))
			attrs := []slog.Attr{group}
			switch refusal {
			case sinkTooDeep:
				for range maxGroupDepth {
					attrs[0] = keyedGroup(sinkGroupKey, attrs[0])
				}
			case sinkNoNodes:
				attrs = make([]slog.Attr, maxAttrNodes+1)
				for i := range attrs[:maxAttrNodes] {
					attrs[i] = slog.String(keyUser, "budget-padding")
				}
				attrs[maxAttrNodes] = group
			case sinkTooWide:
				attrs[0].Key = strings.Repeat("Q", maxValueBytes) + keyPassword
			}
			sink := &captureHandler{}
			logSlogParityRecord(t, NewHandler(sink, nil), "inline refusal", attrs)
			if calls != 0 {
				t.Error("refused inline group resolved one of its descendants")
			}
		})
	}
}

func TestSlogOversizedRawKeyWorkIsBounded(t *testing.T) {
	t.Parallel()
	key := strings.Repeat("Q", 2<<20) + keyPassword
	attr := keyedAttr(key, slog.StringValue("fixture"))
	result := testing.Benchmark(func(b *testing.B) {
		b.Helper()
		sink := &captureHandler{}
		handler := NewHandler(sink, nil)
		record := slog.NewRecord(time.Time{}, slog.LevelInfo, "raw key", 0)
		record.AddAttrs(attr)
		for b.Loop() {
			sink.attrs = sink.attrs[:0]
			if err := handler.Handle(b.Context(), record); err != nil {
				b.Fatal(err)
			}
		}
	})
	if got := result.AllocedBytesPerOp(); got > maxValueBytes {
		t.Errorf(
			"2 MiB key allocated %d bytes during handling; want at most %d",
			got,
			maxValueBytes,
		)
	}
}
