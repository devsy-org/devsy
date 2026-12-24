package redact

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"testing"
	"unicode/utf8"
)

const valueFixture = "value-fixture-0123456789"

type brokenError struct{}

func (*brokenError) Error() string { panic("broken") }

type nilPointerStringer struct{ text string }

func (s *nilPointerStringer) String() string { return s.text }

func valueRedactor() *Redactor {
	return New(Options{Values: []string{valueFixture}})
}

func TestRedactValueSurvivesBrokenReceivers(t *testing.T) {
	t.Parallel()
	r := valueRedactor()
	var nilStringer *nilPointerStringer
	var nilError *brokenError
	for _, check := range []struct {
		input any
		want  any
	}{
		{&brokenError{}, "[error *redact.brokenError]"},
		{error(nilError), "[error *redact.brokenError]"},
		{nilStringer, nil},
	} {
		if got := r.redactValue(check.input); got != check.want {
			t.Errorf("%T: got %v, want %v", check.input, got, check.want)
		}
	}
}

func TestRedactValueHandlesWrappedErrors(t *testing.T) {
	t.Parallel()
	r := valueRedactor()
	err := fmt.Errorf("call failed: %w", errors.New("token "+valueFixture))
	got, _ := r.redactValue(err).(string)
	if got != "[error *fmt.wrapError]" {
		t.Errorf("got %q", got)
	}
}

func TestRedactValueTruncatesLargeText(t *testing.T) {
	t.Parallel()
	r := valueRedactor()
	for _, prefix := range []string{"public context ", valueFixture, "password=", "authorization: "} {
		input := prefix + strings.Repeat("x", maxValueBytes+1-len(prefix))
		if got := r.redactValue(input); got != valueOverflow("[truncated 65537 bytes]") {
			t.Errorf("prefix %q: expected a marker alone, got %s", prefix, clip(fmt.Sprint(got)))
		}
	}
}

func TestRedactValueDistinguishesOverflowFromUserText(t *testing.T) {
	t.Parallel()
	const marker = "[truncated 65537 bytes]"
	r := valueRedactor()
	literal := r.redactValue(marker)
	if literal != marker {
		t.Fatalf("literal marker is not ordinary text: got %T %q", literal, literal)
	}
	overflow := r.redactValue(strings.Repeat("x", maxValueBytes+1))
	if overflow == literal {
		t.Fatalf("overflow is indistinguishable from literal text: got %T %q", overflow, overflow)
	}
	if overflow != valueOverflow(marker) {
		t.Errorf("expected a typed marker, got %T %q", overflow, overflow)
	}
}

func TestRedactValuePreflightGuardsEncodedOverflow(t *testing.T) {
	t.Parallel()
	const registered = `"[truncated 65536 bytes]"`
	r := New(Options{Values: []string{registered}})
	number := json.Number(strings.Repeat("1", maxValueBytes+1))
	value := r.redactValue(number)
	encoded, err := json.Marshal(value)
	if err != nil || r.ContainsValue(string(encoded)) {
		t.Fatalf(
			"preflight overflow serialized to a registered value: got %q, error %v",
			encoded,
			err,
		)
	}
	if value != valueOverflow(defaultMask) {
		t.Errorf("guarded overflow must retain its type, got %T %q", value, value)
	}
}

func TestRedactValueChecksOverflowFallback(t *testing.T) {
	t.Parallel()
	r := New(Options{
		Mask:   "configured",
		Values: []string{`"[truncated 65537 bytes]"`, `"configured"`},
	})
	overflow := r.redactValue(strings.Repeat("x", maxValueBytes+1))
	if overflow != valueOverflow(defaultMask) {
		t.Fatalf(
			"expected the safe default fallback with overflow type, got %T %q",
			overflow,
			overflow,
		)
	}
}

func TestRedactValueChecksRawConfiguredMask(t *testing.T) {
	t.Parallel()
	const fixture = "<synthetic>"
	const mask = `\u003csynthetic\u003e`
	r := New(Options{Mask: mask, Values: []string{fixture, "42", "truncated"}})
	if !r.ContainsValue(mask) {
		t.Fatal("expected the raw configured mask to match the escaped fixture")
	}
	for _, check := range []struct {
		name  string
		input any
		want  any
	}{
		{"scalar", 42, defaultMask},
		{"raw overflow", strings.Repeat("x", maxValueBytes+1), valueOverflow(defaultMask)},
	} {
		if got := r.redactValue(check.input); got != check.want {
			t.Errorf("%s: expected safe default mask, got %T %q", check.name, got, got)
		}
	}
}

func TestRedactValueChecksRawReplacementAfterEncodedMatch(t *testing.T) {
	t.Parallel()
	r := New(Options{
		Mask:   `\u003csynthetic\u003e`,
		Values: []string{"<synthetic>", `"[truncated 65536 bytes]"`},
	})
	input := json.Number(strings.Repeat("1", maxValueBytes+1))
	if got := r.redactValue(input); got != valueOverflow(defaultMask) {
		t.Errorf("preflight: expected the safe default fallback, got %T %q", got, got)
	}
}

func TestRedactValueSignalsOmissionWhenNoSafeFallbackFits(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: "configured", Values: []string{`"`}})
	overflow := r.redactValue(strings.Repeat("x", maxValueBytes+1))
	if _, omitted := overflow.(valueOmitted); !omitted {
		t.Errorf("expected a separate omission signal, got %T", overflow)
	}
	if encoded, err := json.Marshal(overflow); err == nil || len(encoded) != 0 {
		t.Fatalf("expected omission rather than a registered token, got %q, error %v", encoded, err)
	}
}

func TestRedactValueStringOutputBoundary(t *testing.T) {
	t.Parallel()
	r := valueRedactor()
	for _, unit := range []string{"x", "<", "\n", "\uFFFD"} {
		encoded, err := json.Marshal(unit)
		if err != nil {
			t.Fatal(err)
		}
		content := strings.Repeat(unit, (maxValueBytes-2)/(len(encoded)-2))
		content += strings.Repeat("x", (maxValueBytes-2)%(len(encoded)-2))
		fit, err := json.Marshal(r.redactValue(content))
		if err != nil || len(fit) != maxValueBytes {
			t.Fatalf("unit %q: encoded size = %d, error = %v", unit, len(fit), err)
		}
		omitted := valueOverflow(fmt.Sprintf("[truncated %d bytes]", len(content)+1))
		if got := r.redactValue(content + "x"); got != omitted {
			t.Errorf("unit %q: expected a marker, got %s", unit, clip(fmt.Sprint(got)))
		}
	}
}

func TestRedactValueScalarKinds(t *testing.T) {
	t.Parallel()
	type namedString string
	r := New(Options{Values: []string{valueFixture, "271828"}})
	for _, check := range []struct {
		input any
		want  any
	}{
		{nil, nil},
		{true, true},
		{int16(13), int64(13)},
		{uint8(7), uint64(7)},
		{float32(1.25), float32(1.25)},
		{float64(13.5), float64(13.5)},
		{math.Inf(1), "[redacted float64]"},
		{math.NaN(), "[redacted float64]"},
		{json.Number("1e+6"), json.Number("1e+6")},
		{json.Number("01"), "01"},
		{json.Number(valueFixture), defaultMask},
		{271828, defaultMask},
		{namedString(valueFixture), defaultMask},
		{"prefix \xff suffix", "prefix \uFFFD suffix"},
	} {
		if got := r.redactValue(check.input); got != check.want {
			t.Errorf(
				"%T %v: got %T %v, want %T %v",
				check.input,
				check.input,
				got,
				got,
				check.want,
				check.want,
			)
		}
	}
}

func TestRedactValueRejectsConfiguredMaskExpansion(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: strings.Repeat("<", maxValueBytes), Values: []string{"271828"}})
	if got := r.redactValue(271828); got != defaultMask {
		t.Errorf("number: expected default mask, got %s", clip(fmt.Sprint(got)))
	}
	input := strings.Repeat("password=271828 ", 1024)
	omitted := valueOverflow(fmt.Sprintf("[truncated %d bytes]", len(input)))
	if got := r.redactValue(input); got != omitted {
		t.Errorf("text: expected a marker, got %s", clip(fmt.Sprint(got)))
	}
}

func TestRedactValueChecksRepairedUTF8(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"sample\uFFFD\u2028end"}})
	if got := r.redactValue("sample\xff\u2028end"); got != defaultMask {
		t.Errorf("expected the normalized registered value to be masked, got %q", got)
	}
}

func TestRedactValuePointerDepthAndCycles(t *testing.T) {
	t.Parallel()
	var cycle any
	cycle = &cycle
	r := valueRedactor()
	if got := r.redactValue(cycle); got != "[redacted *interface {}]" {
		t.Errorf("cycle: got %v", got)
	}
	var value any = valueFixture
	for range maxValueDepth {
		parent := value
		value = &parent
	}
	if got := r.redactValue(value); got != "[redacted string]" {
		t.Errorf("depth limit: got %v", got)
	}
}

func FuzzRedactValueScalarText(f *testing.F) {
	for _, seed := range []string{"", "context", "bad bytes \xff", `{"password":"sample"}`} {
		f.Add(seed)
	}
	r := valueRedactor()
	f.Fuzz(func(t *testing.T, public string) {
		value := r.redactValue(public + " " + valueFixture)
		rendered, err := json.Marshal(value)
		if err != nil || len(rendered) > maxValueBytes {
			t.Fatalf("rendered size = %d, error = %v", len(rendered), err)
		}
		assertRedactedValueText(t, value)
	})
}

func assertRedactedValueText(t *testing.T, value any) {
	t.Helper()
	var rendered string
	switch value := value.(type) {
	case valueOverflow:
		rendered = string(value)
	case string:
		rendered = value
	default:
		t.Fatalf("expected string or overflow, got %T", value)
	}
	if !utf8.ValidString(rendered) || strings.Contains(rendered, valueFixture) {
		t.Fatal("output must be valid UTF-8 without the registered value")
	}
}

func BenchmarkRedactValueOversizedText(b *testing.B) {
	r := valueRedactor()
	for _, size := range []int{1 << 20, 16 << 20} {
		b.Run(fmt.Sprintf("%dMiB", size>>20), func(b *testing.B) {
			input := any(strings.Repeat("x", size))
			b.ReportAllocs()
			for b.Loop() {
				r.redactValue(input)
			}
		})
	}
}
