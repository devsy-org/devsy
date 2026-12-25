package redact

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestValueJSONBytesOutputOverflowIsTyped(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: strings.Repeat("m", 4096)})
	input := `[` + strings.Repeat(`{"password":0},`, 1030) + `0]`
	if got := r.redactValue([]byte(input)); got != valueOverflow("[truncated 65536 bytes]") {
		t.Errorf("oversized JSON document: expected typed overflow, got %T", got)
	}
}

func TestValueMalformedBytesPriceNormalizedOutput(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: strings.Repeat("m", 65)})
	for _, delta := range []int{-1, 0, 1} {
		leaf := strings.Repeat("<", 10921) + strings.Repeat("x", 5+delta)
		input := []byte("\xff\xff" + leaf)
		assertCompositeMarshalBoundary(t, r, marshalBoundary{
			input: input, want: "\uFFFD" + leaf, delta: delta,
		})
	}
}

func TestValueJSONBytesKeepNaturalNames(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"!structured-alias"}})
	inputs := []string{
		`{"!structured-alias":"masked key","***":"natural key","***_1":"natural suffix"}`,
		`{"***_1":"natural suffix","***":"natural key","!structured-alias":"masked key"}`,
	}
	const want = `{"***":"natural key","***_1":"natural suffix","***_2":"masked key"}`
	for _, input := range inputs {
		if got := encodeCompositeValue(t, r.redactValue([]byte(input))); got != want {
			t.Errorf("natural JSON names changed: got %s, want %s", got, want)
		}
	}
}

func TestValueJSONBytesPriceLikeReflectedValues(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, delta := range []int{-1, 0, 1} {
		leaf := strings.Repeat("<", 10921) + strings.Repeat("x", 4+delta)
		input := []byte(`[1,"` + leaf + `"]`)
		want := []any{1, leaf}
		assertCompositeMarshalBoundary(
			t,
			r,
			marshalBoundary{input: input, want: want, delta: delta},
		)
		assertCompositeMarshalBoundary(t, r, marshalBoundary{input: want, want: want, delta: delta})
	}
}

func TestValueJSONBytesKeepLiteralMarkerAsData(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	got := r.redactValue([]byte(sanitizeJSONOverRenderJSON))
	if raw, ok := got.(json.RawMessage); !ok || string(raw) != sanitizeJSONOverRenderJSON {
		t.Errorf("literal JSON marker was not retained as data: got %T", got)
	}
}

func TestValueJSONBytesCheckNativeUnescapedEncoding(t *testing.T) {
	t.Parallel()
	const mask = "<masked>"
	const blocked = `{"password":"<masked>"}`
	r := New(Options{Mask: mask, Values: []string{blocked}})
	input := []byte(`{"password":"example"}`)
	if got, want := encodeCompositeValue(
		t,
		r.redactValue(input),
	), encodeCompositeValue(
		t,
		mask,
	); got != want {
		t.Errorf("expected document mask after alternate encoding check, got %s", got)
	}
}

func TestValueMalformedBytesStillCheckOriginal(t *testing.T) {
	t.Parallel()
	const malformed = "fixture\xff\xfflabel"
	r := New(Options{Values: []string{malformed}})
	if got := r.redactValue([]byte(malformed)); got != defaultMask {
		t.Errorf("original registered text was not masked: got %T", got)
	}
}

func TestValueJSONBytesKeepPEMMaskingAcrossTokens(t *testing.T) {
	t.Parallel()
	const input = `["-----BEGIN PRIVATE KEY-----","fixture-part","-----END PRIVATE KEY-----","tail"]`
	r := New(Options{})
	wire := encodeCompositeValue(t, r.redactValue([]byte(input)))
	if strings.Contains(wire, "fixture-part") || !strings.Contains(wire, "tail") {
		t.Error("PEM masking did not stop at the end token")
	}
}

func TestValueJSONBytesPriceFinalPEMDocument(t *testing.T) {
	t.Parallel()
	mask := strings.Repeat("m", 4096)
	r := New(Options{Mask: mask})
	input := []byte(`["-----BEGIN PRIVATE KEY-----",` +
		`{"a":0,"b":0,"c":0,"d":0,"e":0,"f":0,"g":0,"h":0,"i":0},` +
		`"-----END PRIVATE KEY-----","tail"]`)
	want := encodeCompositeValue(t, []any{mask, map[string]string{mask: mask}, mask, "tail"})
	const size = 16406
	if len(want) != size {
		t.Fatalf("invalid reference length %d", len(want))
	}
	walk := valueWalk{redactor: r, inputLeft: maxValueBytes, outputLeft: maxValueBytes}
	walk.checked(reflect.ValueOf(input), 0)
	got := encodeCompositeValue(t, r.redactValue(input))
	if priced := maxValueBytes - walk.outputLeft; priced != size || got != want {
		t.Errorf(
			"expected %d priced and emitted bytes, got %d priced and %d emitted",
			size,
			priced,
			len(got),
		)
	}
}
