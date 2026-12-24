package redact

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func nestedHitDoc(t *testing.T, hits, depth int) string {
	t.Helper()
	doc := mustMarshalString(t, strings.Repeat("password=zz ", hits))
	doc = `{"a":` + doc + `}`
	for range depth {
		doc = `{"k":` + mustMarshalString(t, doc) + `}`
	}
	return doc
}

// encodedLen is the length of mask after rounds of JSON string encoding, quotes
// left out.
func encodedLen(t *testing.T, mask string, rounds int) int {
	t.Helper()
	for range rounds {
		data, err := json.Marshal(mask)
		if err != nil {
			t.Fatal(err)
		}
		mask = string(data[1 : len(data)-1])
	}
	return len(mask)
}

// A mask that JSON escapes grows again in every embedded document it sits in.
// The budget counts that growth before the nested result is built, so a
// document whose masks pass the cap only once escaped is withheld at small
// cost, and one that fits is returned within the cap. TotalAlloc is process
// wide, so the test runs serially.
//
//nolint:paralleltest // allocation counters are per process
func TestNestedEscapedMasksAreBudgetedBeforeTheyAreBuilt(t *testing.T) {
	for _, unit := range []string{`"`, `\`, `<`, "\x01"} {
		for depth := 1; depth <= 3; depth++ {
			checkNestedBudget(t, unit, depth)
		}
	}
}

func checkNestedBudget(t *testing.T, unit string, depth int) {
	t.Helper()
	mask := strings.Repeat(unit, 1<<16)
	r := New(Options{Mask: mask})
	hits := sanitizeJSONRendered/jsonStringLen(mask) - 1
	doc := nestedHitDoc(t, hits, depth)
	var got any
	used := allocatedBy(func() { got = r.SanitizeJSON([]byte(doc)) })
	withheld := strings.Contains(fmt.Sprint(got), "[value withheld")
	if text, ok := got.(string); ok && len(text) > sanitizeJSONRendered {
		t.Errorf("%q depth %d: output of %d bytes", unit, depth, len(text))
	}
	if hits*encodedLen(t, mask, depth+1) <= sanitizeJSONRendered {
		return
	}
	if !withheld {
		t.Errorf("%q depth %d: over the cap and not withheld: %.40q", unit, depth, fmt.Sprint(got))
	}
	if used > 24<<20 {
		t.Errorf("%q depth %d: %d MiB allocated before the withhold", unit, depth, used>>20)
	}
}

// The count of an encoded mask is the length of the mask encoded that many
// times, for every kind of byte JSON rewrites.
func TestEncodedMaskLenMatchesEncoding(t *testing.T) {
	t.Parallel()
	masks := []string{
		"abc", `q"uo\te`, escapingMask, "\x00\x1f\x7f\n\t", "\u2028\u2029", "caf\u00e9 \U0001F600",
		"\ufffd", "<\u2028\"\\",
	}
	for _, mask := range masks {
		for levels := 1; levels <= 4; levels++ {
			if got, want := encodedMaskLen(mask, levels), encodedLen(t, mask, levels); got != want {
				t.Errorf("%q x%d: counted %d, encoded %d", mask, levels, got, want)
			}
		}
	}
}

// Documents that fit are not withheld, at every depth.
func TestNestedEscapedMasksThatFitPass(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: strings.Repeat(`"`, 100)})
	for depth := 0; depth <= 3; depth++ {
		doc := nestedHitDoc(t, 5, depth)
		got := r.SanitizeJSON([]byte(doc))
		if got == sanitizeJSONOverRender || strings.Contains(fmt.Sprint(got), "password=zz") {
			t.Errorf("depth %d: %.80q", depth, got)
		}
	}
}
