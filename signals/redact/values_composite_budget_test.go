package redact

import (
	"encoding/json"
	"math"
	"reflect"
	"strings"
	"testing"
)

const (
	compositeAlternate = "alternate"
	compositeOriginal  = "original"
	compositePrimary   = "primary"
)

func TestRedactCompositeMixedFloatBoundary(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, delta := range []int{-1, 0, 1} {
		leaf := strings.Repeat("<", 10921) + strings.Repeat("x", 4+delta)
		input := []any{float64(1), leaf}
		assertCompositeMarshalBoundary(
			t,
			r,
			marshalBoundary{input: input, want: input, delta: delta},
		)
	}
}

func TestRedactCompositeCompactedBytesBoundary(t *testing.T) {
	t.Parallel()
	const jsonNull = "null"
	r := New(Options{Mask: strings.Repeat("m", 65)})
	for _, delta := range []int{-1, 0, 1} {
		leaf := strings.Repeat("<", 10921) + strings.Repeat("x", 1+delta)
		input := []any{leaf, []byte(strings.Repeat(" ", 100) + jsonNull)}
		got := assertCompositeMarshalBoundary(t, r, marshalBoundary{
			input: input, want: []any{leaf, nil}, delta: delta,
		})
		if walked, ok := got.([]any); ok {
			if raw, ok := walked[1].(json.RawMessage); !ok || string(raw) != jsonNull {
				t.Errorf("delta %d: emitted byte leaf is not compact null: %T", delta, walked[1])
			}
		}
	}
}

func TestRedactCompositeCollisionBoundary(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"alias-fixture-a", "alias-fixture-b"}})
	for _, delta := range []int{-1, 0, 1} {
		output := map[string]string{
			defaultMask:        compositePrimary,
			defaultMask + "_1": compositeOriginal,
			defaultMask + "_2": compositeAlternate,
			"budget_leaf":      "",
		}
		empty, err := json.Marshal(output)
		if err != nil {
			t.Fatal(err)
		}
		target := 65536 + delta - len(empty)
		leaf := strings.Repeat("<", target/6) + strings.Repeat("x", target%6)
		output["budget_leaf"] = leaf
		input := map[string]string{
			"alias-fixture-a":  compositePrimary,
			defaultMask + "_1": compositeOriginal,
			"alias-fixture-b":  compositeAlternate,
			"budget_leaf":      leaf,
		}
		assertCompositeMarshalBoundary(
			t,
			r,
			marshalBoundary{input: input, want: output, delta: delta},
		)
	}
}

func TestRedactCompositeKeepsNaturalAlias(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"!fixtureA", "!fixtureB"}})
	input := map[string]string{
		"!fixtureA":        compositePrimary,
		"!fixtureB":        compositeAlternate,
		defaultMask + "_1": compositeOriginal,
	}
	got := r.redactValue(input)
	const want = `{"***":"primary","***_1":"original","***_2":"alternate"}`
	if wire, err := json.Marshal(got); err != nil || string(wire) != want {
		t.Fatalf("preexisting key was not preserved: got %s, err %v", wire, err)
	}
}

func TestRedactCompositeKeepsNaturalBase(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"!alias-fixture"}})
	input := map[string]string{"!alias-fixture": "replaced", defaultMask: "natural"}
	const want = `{"***":"natural","***_1":"replaced"}`
	if got := encodeCompositeValue(t, r.redactValue(input)); got != want {
		t.Errorf("original base key lost ownership: got %s, want %s", got, want)
	}
}

func TestRedactCompositePreservesFloatEncodings(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, value := range []any{float32(1e-6), float64(1e21), 1e-7, math.Copysign(0, -1)} {
		input := []any{value, ""}
		empty := encodeCompositeValue(t, input)
		size := 65536 - len(empty)
		input[1] = strings.Repeat("<", size/6) + strings.Repeat("x", size%6)
		assertCompositeMarshalBoundary(t, r, marshalBoundary{input: input, want: input})
	}
}

func TestRedactCompositeDoesNotStripRegisteredPadding(t *testing.T) {
	t.Parallel()
	const padded = "     null"
	r := New(Options{Values: []string{padded}})
	input := []any{[]byte(padded)}
	want := []any{defaultMask}
	if got, expected := encodeCompositeValue(
		t,
		r.redactValue(input),
	), encodeCompositeValue(
		t,
		want,
	); got != expected {
		t.Errorf("registered padded JSON was not masked: got %s, want %s", got, expected)
	}
}

type marshalBoundary struct {
	input, want any
	delta       int
}

func assertCompositeMarshalBoundary(t *testing.T, r *Redactor, check marshalBoundary) any {
	t.Helper()
	const capBytes = 65536
	reference := encodeCompositeValue(t, check.want)
	if len(reference) != capBytes+check.delta {
		t.Fatalf("invalid reference: delta %d, reference length %d", check.delta, len(reference))
	}
	walk := valueWalk{redactor: r, inputLeft: capBytes, outputLeft: capBytes}
	walk.checked(reflect.ValueOf(check.input), 0)
	priced := capBytes - walk.outputLeft
	if priced != len(reference) {
		t.Errorf("delta %d: priced %d bytes, reference %d", check.delta, priced, len(reference))
	}
	got := r.redactValue(check.input)
	wire := encodeCompositeValue(t, got)
	if check.delta > 0 {
		if _, ok := got.(valueOverflow); !ok {
			t.Fatalf("expected typed overflow, got %T", got)
		}
		reference = `"[truncated 65536 bytes]"`
		priced = len(reference)
	}
	if len(wire) != priced || len(wire) > capBytes || wire != reference {
		t.Errorf(
			"delta %d: emitted %d bytes, priced %d, expected %d",
			check.delta,
			len(wire),
			priced,
			len(reference),
		)
	}
	return got
}
