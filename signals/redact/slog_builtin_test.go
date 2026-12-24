package redact

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
)

const builtinOriginalName = "fixture-original-key"

func TestSlogGeneratedNamesRespectStockBuiltins(t *testing.T) {
	t.Parallel()
	shapes := []builtinShape{
		{"record", builtinRecord},
		{"with-attrs", builtinWithAttrs},
		{"anonymous-group", builtinAnonymousGroup},
		{builtinNestedShape, builtinNamedGroup},
	}
	for format, factory := range slogHandlerFactories() {
		for _, key := range []string{slog.TimeKey, slog.LevelKey, slog.MessageKey, slog.SourceKey} {
			t.Run(format+"/"+key, func(t *testing.T) {
				t.Parallel()
				for _, shape := range shapes {
					t.Run(shape.name, func(t *testing.T) {
						assertSlogBuiltin(t, factory, key, shape)
					})
				}
			})
		}
	}
}

type builtinPath func(slog.Handler, slog.Attr) (slog.Handler, []slog.Attr)

const builtinNestedShape = "named-group"

type builtinShape struct {
	name string
	path builtinPath
}

func builtinRecord(h slog.Handler, a slog.Attr) (slog.Handler, []slog.Attr) {
	return h, []slog.Attr{a}
}

func builtinWithAttrs(h slog.Handler, a slog.Attr) (slog.Handler, []slog.Attr) {
	return h.WithAttrs([]slog.Attr{a}), nil
}

func builtinAnonymousGroup(h slog.Handler, a slog.Attr) (slog.Handler, []slog.Attr) {
	return h, []slog.Attr{keyedGroup("", a)}
}

func builtinNamedGroup(h slog.Handler, a slog.Attr) (slog.Handler, []slog.Attr) {
	return h.WithGroup(sinkGroupKey), []slog.Attr{a}
}

func assertSlogBuiltin(t *testing.T, factory slogHandlerFactory, key string, shape builtinShape) {
	t.Helper()
	got := builtinWire(
		t,
		factory,
		builtinCase{key: builtinOriginalName, path: shape.path, redact: New(Options{
			Mask: key, Values: []string{builtinOriginalName},
		})},
	)
	expectedName := key + "_1"
	if shape.name == builtinNestedShape {
		expectedName = key
	}
	want := builtinWire(t, factory, builtinCase{key: expectedName, path: shape.path})
	if got != want {
		t.Errorf("generated %q: got %q, want %q", key, got, want)
	}
	natural := builtinWire(
		t,
		factory,
		builtinCase{key: key, path: shape.path, redact: New(Options{})},
	)
	if stock := builtinWire(t, factory, builtinCase{key: key, path: shape.path}); natural != stock {
		t.Errorf("natural %q: got %q, stock %q", key, natural, stock)
	}
}

func TestSlogJSONChecksAssembledGroup(t *testing.T) {
	t.Parallel()
	const registered = `{"a":"apple","b":"pear"}`
	r := New(Options{Values: []string{registered}})
	fields := []slog.Attr{slog.String(keyLeft, "apple"), slog.String(keyRight, "pear")}
	if r.ContainsValue(fields[0].Value.String()) || r.ContainsValue(fields[1].Value.String()) {
		t.Fatal("fixture has an individual registered leaf")
	}
	for _, bound := range []bool{false, true} {
		assertSlogGroupGuard(t, r, fields, bound)
	}
}

func TestSlogJSONGroupGuardScratchBoundary(t *testing.T) {
	t.Parallel()
	for _, size := range []int{sanitizeJSONRendered - 1, sanitizeJSONRendered, sanitizeJSONRendered + 1} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			t.Parallel()
			assertSlogGroupScratchBoundary(t, size)
		})
	}
}

func assertSlogGroupScratchBoundary(t *testing.T, size int) {
	t.Helper()
	const (
		overhead = len(`{"p":""}`)
		valueLen = maxValueBytes - 2
	)
	repeat, rest := (size-1)/(overhead+valueLen-1), (size-1)%(overhead+valueLen-1)
	pad := strings.Repeat("x", valueLen)
	fields := make([]slog.Attr, 0, repeat+1)
	for range repeat {
		fields = append(fields, keyedAttr("p", slog.StringValue(pad)))
	}
	last := strings.Repeat("x", rest-(overhead-1))
	fields = append(fields, keyedAttr("p", slog.StringValue(last)))
	in := slogSinkInput{attr: keyedGroup(sinkGroupKey, fields...)}
	factory := slogHandlerFactories()[jsonFormat]
	want := slogEncodedField(t, jsonFormat, sinkGroupKey, slogSinkField(t, factory, false, in))
	var out bytes.Buffer
	h := NewHandler(factory(&out, nil), New(Options{Values: []string{builtinOriginalName}}))
	logSlogParityRecord(t, h, in.message, []slog.Attr{in.attr})
	got := slogEncodedField(t, jsonFormat, sinkGroupKey, out.String())
	if size > sanitizeJSONRendered {
		if got != `"`+defaultMask+`"` {
			t.Errorf("oversized group emitted %d bytes instead of the mask", len(got))
		}
		return
	}
	if len(want) != size || got != want {
		t.Errorf("size %d: parity failed: bare %d bytes, wrapped %d", size, len(want), len(got))
	}
}

func assertSlogGroupGuard(t *testing.T, r *Redactor, fields []slog.Attr, bound bool) {
	t.Helper()
	var out bytes.Buffer
	h := NewHandler(slog.NewJSONHandler(&out, nil), r)
	sibling := slog.String(slogSiblingKey, slogSiblingValue)
	attrs := []slog.Attr{keyedGroup(sinkGroupKey, fields...), sibling}
	if bound {
		h = h.WithAttrs([]slog.Attr{sibling}).WithGroup(sinkGroupKey).WithAttrs(fields[:1])
		attrs = fields[1:]
	}
	logSlogParityRecord(t, h, "group check", attrs)
	var got map[string]any
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got[sinkGroupKey] != defaultMask || got[slogSiblingKey] != slogSiblingValue {
		t.Errorf(
			"bound=%t: expected safe group mask and intact sibling; got %q",
			bound,
			out.String(),
		)
	}
}

func TestSlogTextClassifiesOriginalJoinedCredentialPath(t *testing.T) {
	t.Parallel()
	const fixture = "credential-canary-only"
	for _, pair := range [][2]string{{partialKeyMask, "word"}, {"api", "key"}} {
		if credentialKey(pair[0]) || credentialKey(pair[1]) || !credentialKey(pair[0]+"."+pair[1]) {
			t.Fatalf("fixture is not an isolated joined credential path: %q", pair)
		}
		for _, bound := range []bool{false, true} {
			assertSlogJoinedCredential(t, pair, bound, fixture)
		}
	}
}

func assertSlogJoinedCredential(t *testing.T, pair [2]string, bound bool, fixture string) {
	t.Helper()
	var out bytes.Buffer
	h := NewHandler(slog.NewTextHandler(&out, nil), nil)
	leaf := slog.String(keyNote, fixture)
	attrs := []slog.Attr{keyedGroup(pair[0], keyedGroup(pair[1], leaf))}
	if bound {
		h = h.WithGroup(pair[0]).WithAttrs([]slog.Attr{slog.String(keyDetail, "keep")})
		attrs = []slog.Attr{keyedGroup(pair[1], leaf)}
	}
	logSlogParityRecord(t, h, "group check", attrs)
	want := strings.Join([]string{pair[0], pair[1], keyNote}, ".") + "=" + defaultMask
	if got := out.String(); strings.Contains(got, fixture) || !strings.Contains(got, want) {
		t.Errorf("bound=%t: expected joined credential path to mask leaf; got %q", bound, got)
	}
}

func TestSlogStockPricesConfiguredMask(t *testing.T) {
	t.Parallel()
	const size = 11000
	mask := strings.Repeat("<", size)
	for format, factory := range slogHandlerFactories() {
		t.Run(format, func(t *testing.T) {
			t.Parallel()
			r := New(Options{Mask: mask})
			var out bytes.Buffer
			h := NewHandler(factory(&out, nil), r)
			logSlogParityRecord(
				t,
				h,
				"mask check",
				[]slog.Attr{slog.String(keyPassword, sinkNaturalValue)},
			)
			got := slogEncodedField(t, format, keyPassword, out.String())
			bare := slogSinkField(
				t,
				factory,
				false,
				slogSinkInput{attr: slog.String(keyPassword, mask)},
			)
			want := slogEncodedField(t, format, keyPassword, bare)
			if len(want) < size || got != want {
				t.Errorf(
					"configured mask emitted %d bytes, bare sink emitted %d",
					len(got),
					len(want),
				)
			}
		})
	}
}

func TestSlogTextSharesGeneratedNamesAcrossFlattenedGroups(t *testing.T) {
	t.Parallel()
	for _, inlineFirst := range []bool{false, true} {
		assertSlogSharedGeneratedNames(t, inlineFirst)
	}
}

func TestSlogTextRepeatedGeneratedPaths(t *testing.T) {
	t.Parallel()
	const groups = maxAttrNodes / 2
	var out bytes.Buffer
	r := New(Options{Values: []string{builtinOriginalName}})
	h := NewHandler(slog.NewTextHandler(&out, nil), r)
	fields := make([]slog.Attr, groups)
	leaf := keyedAttr(builtinOriginalName, slog.StringValue("value"))
	for i := range fields {
		fields[i] = keyedGroup(sinkGroupKey, leaf)
	}
	logSlogParityRecord(t, h, "alias check", fields)
	final := fmt.Sprintf(" %s.%s_%d=value\n", sinkGroupKey, defaultMask, groups-1)
	if got := out.String(); !strings.HasSuffix(got, final) {
		t.Errorf("final generated key is missing from %d repeated scopes", groups)
	}
}

func assertSlogSharedGeneratedNames(t *testing.T, inlineFirst bool) {
	t.Helper()
	const other = "fixture-secondary-key"
	r := New(Options{Values: []string{builtinOriginalName, other}})
	var out bytes.Buffer
	h := NewHandler(slog.NewTextHandler(&out, nil), r)
	first := keyedAttr(builtinOriginalName, slog.StringValue("first"))
	second := keyedAttr(other, slog.StringValue("second"))
	if inlineFirst {
		h = h.WithAttrs([]slog.Attr{keyedGroup(sinkGroupKey, first)}).WithGroup(sinkGroupKey)
	} else {
		h = h.WithGroup(sinkGroupKey).WithAttrs([]slog.Attr{first})
		second = keyedGroup("", second)
	}
	logSlogParityRecord(t, h, "alias check", []slog.Attr{second})
	want := " " + sinkGroupKey + "." + defaultMask
	if got := out.String(); !strings.Contains(got, want+"=first"+want+"_1=second") {
		t.Errorf(
			"inline first=%t: expected distinct aliases on the same path; got %q",
			inlineFirst,
			got,
		)
	}
}

type builtinCase struct {
	key    string
	path   builtinPath
	redact *Redactor
}

func builtinWire(t *testing.T, factory slogHandlerFactory, c builtinCase) string {
	t.Helper()
	var out bytes.Buffer
	h := factory(&out, nil)
	if c.redact != nil {
		h = NewHandler(h, c.redact)
	}
	h, attrs := c.path(h, keyedAttr(c.key, slog.StringValue(sinkNaturalValue)))
	logSlogParityRecord(t, h, "real message", attrs)
	return out.String()
}
