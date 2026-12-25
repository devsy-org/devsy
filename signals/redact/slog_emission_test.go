package redact

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"
)

func TestSlogTextRenamedParentsReserveEmittedLeaves(t *testing.T) {
	t.Parallel()
	const original, alias = "fixture-original-parent", "scope"
	r := New(Options{Values: []string{original, builtinOriginalName}, Mask: alias})
	for _, variant := range []string{"inline-first", "inline-last", "bound-first", "bound-last"} {
		t.Run(variant, func(t *testing.T) {
			t.Parallel()
			assertSlogTextRenamedParents(t, r, original, variant)
		})
	}
}

func assertSlogTextRenamedParents(t *testing.T, r *Redactor, original, variant string) {
	t.Helper()
	const alias = "scope"
	open := keyedGroup(original, keyedAttr("deep.scope", slog.StringValue("first")))
	other := keyedGroup(
		"scope.deep",
		keyedAttr(builtinOriginalName, slog.StringValue("second")),
	)
	var out bytes.Buffer
	h := NewHandler(slog.NewTextHandler(&out, nil), r)
	attrs := []slog.Attr{open, other}
	switch variant {
	case "inline-last":
		attrs = []slog.Attr{other, open}
	case "bound-first":
		h = h.WithGroup(original).WithAttrs(open.Value.Group())
		attrs = []slog.Attr{keyedGroup("deep", other.Value.Group()...)}
	case "bound-last":
		h = h.WithAttrs([]slog.Attr{other}).WithGroup(original)
		attrs = open.Value.Group()
	}
	logSlogParityRecord(t, h, "aliases", attrs)
	wire := out.String()
	if strings.Count(wire, " "+alias+".deep."+alias+"=") != 1 ||
		!strings.Contains(wire, "=second") || !strings.Contains(wire, "=first") {
		t.Errorf("natural key or renamed group leaf lost: %q", wire)
	}
}

func TestSlogAliasRetriesRejectedSuffix(t *testing.T) {
	t.Parallel()
	for format, factory := range slogHandlerFactories() {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			const first, second, third = "msg_1", "msg_2", "msg_3"
			r := New(Options{Mask: "msg", Values: []string{builtinOriginalName, first, second}})
			var out bytes.Buffer
			h := NewHandler(factory(&out, nil), r)
			attr := keyedAttr(builtinOriginalName, slog.StringValue(sinkNaturalValue))
			logSlogParityRecord(t, h, "alias retry", []slog.Attr{attr})
			if wire := out.String(); !strings.Contains(wire, third) ||
				!strings.Contains(wire, sinkNaturalValue) || r.ContainsValue(wire) {
				t.Errorf("expected fitting field under third suffix: %q", wire)
			}
		})
	}
}

func TestSlogTextRenamedGroupReservesDescendantPrefix(t *testing.T) {
	t.Parallel()
	const raw = "fixture-renamed-parent"
	const mask = "joined"
	const child, other = "child", "other"
	r := New(Options{Mask: mask, Values: []string{raw}})
	first := keyedGroup("root."+raw, slog.String(child, "first"))
	second := keyedGroup("root", keyedGroup(raw, slog.String(other, "second")))
	var out bytes.Buffer
	h := NewHandler(slog.NewTextHandler(&out, nil), r)
	logSlogParityRecord(t, h, "prefix", []slog.Attr{first, second})
	line := out.String()
	if !strings.Contains(line, " root.joined.child=first") ||
		!strings.Contains(line, " root.joined_1.other=second") {
		t.Errorf("generated group did not respect emitted descendant prefix: %q", line)
	}
}

func TestSlogNormalizedMaskMatchesStockSink(t *testing.T) {
	t.Parallel()
	for format, factory := range slogHandlerFactories() {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			assertSlogNormalizedMask(t, format, factory)
		})
	}
}

func assertSlogNormalizedMask(t *testing.T, format string, factory slogHandlerFactory) {
	t.Helper()
	const input = "fixture\xff registered"
	const first, second = "a", "b"
	type namedString string
	body := strings.Repeat("<", maxValueBytes/3)
	if format == jsonFormat {
		body = strings.Repeat("x", maxValueBytes/3)
	}
	invalid := body + strings.Repeat("\xff", maxValueBytes)
	want := body + utf8Replacement
	var got, bare bytes.Buffer
	h := NewHandler(factory(&got, nil), New(Options{Values: []string{input}, Mask: invalid}))
	attrs := []slog.Attr{slog.String(first, input), slog.Any(second, namedString(input))}
	expected := []slog.Attr{slog.String(first, want), slog.String(second, want)}
	logSlogParityRecord(t, h, input, attrs)
	logSlogParityRecord(t, factory(&bare, nil), want, expected)
	if !bytes.Equal(got.Bytes(), bare.Bytes()) {
		t.Errorf("normalized mask record got %d bytes, want %d", got.Len(), bare.Len())
	}
}

func TestSlogRootChecksCombinedMember(t *testing.T) {
	t.Parallel()
	for format, factory := range slogHandlerFactories() {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			assertSlogRootMemberGuard(t, format, factory)
		})
	}
}

func TestSlogJSONAnonymousGroupChecksOnlyEmittedFragment(t *testing.T) {
	t.Parallel()
	const key = "leaf"
	r := New(Options{Values: []string{`{"leaf":"ordinary"}`}})
	in := slogSinkInput{attr: keyedGroup("", slog.String(key, "ordinary"))}
	factory := slogHandlerFactories()[jsonFormat]
	want := slogSinkField(t, factory, false, in)
	var out bytes.Buffer
	h := NewHandler(factory(&out, nil), r)
	logSlogParityRecord(t, h, in.message, []slog.Attr{in.attr})
	if got := out.String(); got != want {
		t.Errorf("anonymous group got %q, want %q", got, want)
	}
}

func TestSlogJSONRetriesCompleteGroupFallback(t *testing.T) {
	t.Parallel()
	const rejected = `"scope":"opaque"`
	const registered = `{"left":"apple","right":"pear"}`
	const left, right = "left", "right"
	r := New(Options{Mask: "opaque", Values: []string{registered, rejected}})
	group := keyedGroup(sinkGroupKey, slog.String(left, "apple"), slog.String(right, "pear"))
	var out bytes.Buffer
	h := NewHandler(slog.NewJSONHandler(&out, nil), r)
	logSlogParityRecord(t, h, "group fallback", []slog.Attr{group})
	if got := out.String(); !strings.Contains(got, `"scope":"***"`) || r.ContainsValue(got) {
		t.Errorf("group did not retry the default mask: %q", got)
	}
}

func assertSlogRootMemberGuard(t *testing.T, format string, factory slogHandlerFactory) {
	t.Helper()
	const key, value = "fixture_key", "fixture_value"
	const mask = "opaque"
	combined := key + "=" + value
	rejected := key + "=" + mask
	want := key + "=" + defaultMask
	if format == jsonFormat {
		combined = `"` + key + `":"` + value + `"`
		rejected = `"` + key + `":"` + mask + `"`
		want = `"` + key + `":"` + defaultMask + `"`
	}
	r := New(Options{Mask: mask, Values: []string{combined, rejected}})
	attr := slog.String(key, value)
	bare := slogSinkField(t, factory, false, slogSinkInput{attr: attr})
	if !strings.Contains(bare, combined) || r.ContainsValue(key) || r.ContainsValue(value) {
		t.Fatal("fixture does not isolate the combined member")
	}
	var out bytes.Buffer
	h := NewHandler(factory(&out, nil), r)
	logSlogParityRecord(
		t,
		h,
		"guard",
		[]slog.Attr{attr, slog.String(slogSiblingKey, slogSiblingValue)},
	)
	if wire := out.String(); r.ContainsValue(wire) ||
		!strings.Contains(wire, want) || !strings.Contains(wire, slogSiblingValue) {
		t.Errorf("combined member leaked or sibling was lost: %q", wire)
	}
}

func BenchmarkSlogLongMaskUnusedByAnyLeaves(b *testing.B) {
	for format, factory := range slogHandlerFactories() {
		for _, count := range []int{1, 64} {
			b.Run(fmt.Sprintf("%s/%d", format, count), func(b *testing.B) {
				benchmarkUnusedSlogMask(b, factory, count)
			})
		}
	}
}

func benchmarkUnusedSlogMask(b *testing.B, factory slogHandlerFactory, count int) {
	b.Helper()
	b.ReportAllocs()
	h := NewHandler(factory(io.Discard, nil), New(Options{Mask: strings.Repeat("<", 11000)}))
	record := slog.NewRecord(time.Time{}, slog.LevelInfo, "ordinary record", 0)
	const name = "sample"
	for range count {
		record.AddAttrs(slog.Any(name, []int{42}))
	}
	for b.Loop() {
		if err := h.Handle(b.Context(), record); err != nil {
			b.Fatal(err)
		}
	}
}
