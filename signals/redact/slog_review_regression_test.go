package redact

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSlogRootAliasSearchIncludesBoundNamespace(t *testing.T) {
	t.Parallel()
	for format, factory := range slogHandlerFactories() {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			assertSlogRootAliasBound(t, format, factory)
		})
	}
}

func assertSlogRootAliasBound(t *testing.T, format string, factory slogHandlerFactory) {
	t.Helper()
	const renamed = "fixture-renamed-root"
	r := New(Options{Mask: slog.MessageKey, Values: []string{renamed}})
	reserved := make([]slog.Attr, maxAttrNodes)
	for i := range reserved {
		key := slog.MessageKey + "_" + strconv.Itoa(i+1)
		reserved[i] = keyedAttr(key, slog.BoolValue(true))
	}
	var out bytes.Buffer
	h := NewHandler(factory(&out, nil), r).WithAttrs(reserved)
	logSlogParityRecord(t, h, "bound aliases", []slog.Attr{slog.String(renamed, sinkNaturalValue)})
	assertSlogBoundAlias(t, format, out.String())
}

func assertSlogBoundAlias(t *testing.T, format, line string) {
	t.Helper()
	last := slog.MessageKey + "_" + strconv.Itoa(maxAttrNodes)
	next := slog.MessageKey + "_" + strconv.Itoa(maxAttrNodes+1)
	if format != jsonFormat {
		if !strings.Contains(line, " "+last+"=true ") ||
			!strings.HasSuffix(line, " "+next+"="+sinkNaturalValue+"\n") {
			t.Errorf("last bound suffix or ordinary record field at %s was lost", next)
		}
		return
	}
	if slogEncodedField(t, format, last, line) != flagTrue ||
		slogEncodedField(t, format, next, line) != strconv.Quote(sinkNaturalValue) {
		t.Errorf("last bound suffix or ordinary record field at %s was lost", next)
	}
}

func TestSlogTextGroupAliasesShareJoinedHistory(t *testing.T) {
	t.Parallel()
	const root, original, mask = "outer", "fixture-renamed-group", "branch"
	const dropped, kept, natural = "erased", "kept", "outer.branch.path"
	key := root + "." + mask + "_1." + dropped + "="
	values := []string{original, key + "first", key + mask, key + defaultMask}
	r := New(Options{Mask: mask, Values: values})
	one := keyedGroup(root+"."+original, slog.String(dropped, "first"))
	two := keyedGroup(root, keyedGroup(original, slog.String(kept, "second")))
	var out bytes.Buffer
	h := NewHandler(slog.NewTextHandler(&out, nil), r).WithAttrs([]slog.Attr{one})
	logSlogParityRecord(t, h, "group aliases", []slog.Attr{two, slog.String(natural, "original")})
	if line := out.String(); !strings.Contains(line, " outer.branch_2.kept=second") ||
		!strings.Contains(
			line,
			" outer.branch.path=original",
		) || strings.Contains(line, dropped+"=") {
		t.Errorf("the next scope forgot the claimed group suffix: %q", line)
	}
}

func TestSlogAliasBudgetChargesOccupiedCandidates(t *testing.T) {
	t.Parallel()
	const base = "alias"
	stock := redactingHandler{mode: slogJSON}
	walk := stock.attrWalk(t.Context(), maxAttrNodes)
	walk.aliasLeft = 2
	members := []slogMember{{name: base}, {name: base + "_1"}, {name: base + "_2"}}
	scope := slogScope{names: newSlogNames(members)}
	if name, ok := walk.claimSlogName(
		slogMember{name: base, generated: true},
		scope,
	); ok ||
		walk.aliasLeft != 0 {
		t.Errorf("alias after budget was spent: %q, attempts left %d", name, walk.aliasLeft)
	}
}

func TestSlogMessageChecksCompleteWireMember(t *testing.T) {
	t.Parallel()
	for format, factory := range slogHandlerFactories() {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			checkSlogMessageMember(t, format, factory)
		})
	}
}

func checkSlogMessageMember(t *testing.T, format string, factory slogHandlerFactory) {
	t.Helper()
	const msg, mask = "fixture message", "opaque"
	member := func(value string) string {
		line := slogSinkField(t, factory, false, slogSinkInput{message: value})
		value = slogEncodedField(t, format, slog.MessageKey, line)
		if format == jsonFormat {
			return `"msg":` + value
		}
		return "msg=" + value
	}
	values := []string{member(msg), member(mask)}
	r := New(Options{Mask: mask, Values: values})
	var out bytes.Buffer
	h := NewHandler(factory(&out, nil), r)
	logSlogParityRecord(t, h, msg, []slog.Attr{slog.String(slogSiblingKey, slogSiblingValue)})
	if line := out.String(); r.ContainsValue(line) ||
		!strings.Contains(line, member(defaultMask)) ||
		!strings.Contains(line, slogSiblingValue) {
		t.Errorf("complete message member was not replaced: %q", line)
	}
	out.Reset()
	values = append(values, member(defaultMask), member(""))
	h = NewHandler(factory(&out, nil), New(Options{Mask: mask, Values: values}))
	logSlogParityRecord(t, h, msg, nil)
	if out.Len() != 0 {
		t.Errorf("record with no safe message candidate was forwarded: %q", out.String())
	}
	attr := slog.String(slogSiblingKey, slogSiblingValue)
	in := slogSinkInput{message: "ordinary fitting message", attr: attr}
	logSlogParityRecord(t, h, in.message, []slog.Attr{in.attr})
	if want := slogSinkField(t, factory, false, in); out.String() != want {
		t.Errorf(
			"ordinary record with blocked fallback messages: got %q, want %q",
			out.String(),
			want,
		)
	}
}

func BenchmarkSlogOrdinaryStringsWithLongMask(b *testing.B) {
	for format, factory := range slogHandlerFactories() {
		for _, maskBytes := range []int{3, 11000} {
			b.Run(fmt.Sprintf("%s/%d", format, maskBytes), func(b *testing.B) {
				benchmarkSlogOrdinaryStrings(b, factory, maskBytes)
			})
		}
	}
}

func benchmarkSlogOrdinaryStrings(b *testing.B, factory slogHandlerFactory, maskBytes int) {
	b.Helper()
	b.ReportAllocs()
	mask := strings.Repeat("m", maskBytes)
	r := New(Options{Mask: mask, Values: []string{"registered fixture"}})
	h := NewHandler(factory(io.Discard, nil), r)
	record := slog.NewRecord(time.Time{}, slog.LevelInfo, "normal message", 0)
	const one, two = "plain", "named"
	type namedString string
	for range 32 {
		record.AddAttrs(slog.String(one, "text"), slog.Any(two, namedString("input")))
	}
	for b.Loop() {
		if err := h.Handle(b.Context(), record); err != nil {
			b.Fatal(err)
		}
	}
}
