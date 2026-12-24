package redact

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

// The suffix of an alias is charged before the alias is built, and a failed
// charge leaves no trace.
func TestAliasSuffixIsChargedBeforeItIsBuilt(t *testing.T) {
	t.Parallel()
	var calls []int
	deny := func(n int) bool { calls = append(calls, n); return false }
	reserved, last := map[string]bool{"k": true}, map[string]int{}
	if alias, ok := unusedKeyWithin("k", reserved, last, deny); ok || alias != "" {
		t.Fatalf("denied charge returned %q, %v", alias, ok)
	}
	if !slices.Equal(calls, []int{2}) || len(reserved) != 1 || len(last) != 0 {
		t.Fatalf("calls %v, reserved %v, last %v", calls, reserved, last)
	}
}

// Each candidate alias is charged once.
func TestAliasCandidatesAreChargedOneByOne(t *testing.T) {
	t.Parallel()
	var calls []int
	allow := func(n int) bool { calls = append(calls, n); return true }
	reserved := map[string]bool{"k": true, "k_1": true}
	if alias, ok := unusedKeyWithin("k", reserved, map[string]int{}, allow); !ok || alias != "k_2" {
		t.Fatalf("got %q, %v, want k_2", alias, ok)
	}
	if !slices.Equal(calls, []int{2, 2}) {
		t.Fatalf("one charge for each candidate, got %v", calls)
	}
}

// Two keys read as the mask, and the budget holds both of them and the first
// value but not the suffix of the alias: the object is dropped at the alias.
func TestAliasThatExhaustsTheBudgetDropsTheObject(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{regsecretWord}, Mask: strings.Repeat("M", 100)})
	s := &jsonSanitizer{r: r, left: 5 + 2*102 + 1}
	got := s.object(map[string]any{"regsecret-a": jsonZero, "regsecret-b": jsonZero})
	if got != nil {
		t.Fatalf("got %v, want the object dropped", got)
	}
}

const (
	jsonZero      = "0"
	regsecretWord = "regsecret"
)

// cleanKeys stops at the first key that spends the budget instead of cleaning
// the rest.
func TestCleanKeysStopsAtTheFirstFailedCharge(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{regsecretWord}, Mask: strings.Repeat("M", 100)})
	values := make(map[string]any)
	for i := range 50 {
		values[fmt.Sprintf("regsecret-%02d", i)] = jsonZero
	}
	s := &jsonSanitizer{r: r, left: 250}
	display := map[string]string{}
	_, ok := s.cleanKeys(values, nil, display, map[string]bool{})
	if ok || len(display) > 3 {
		t.Fatalf("ok %v after %d keys, want a stop within 3", ok, len(display))
	}
}

// The probe count is the real replacement count: the budget check holds at the
// exact cost of the real output and fails one byte below it, for values that
// normalize, hide a registered value in an escape or repeat a key. A mask over
// the mask limit has no cost, so any value with a mask does not fit.
func TestProbeCountIsTheRealReplacementCount(t *testing.T) {
	t.Parallel()
	values := []string{
		`{"a":"\u0021","a":"\u0021"}`,
		`{"k":"regsecret","k":"regsecret"}`,
		`{"a":"\u0072egsecret"}`,
		`"regsecret and regsecret and regsecret"`,
		`"!!! ### !#! regsecret !#!"`,
		`["regsecret","\u0021","regsecret"]`,
		`plain text with nothing`,
	}
	for _, size := range []int{9, 1000, 65537} {
		mask := strings.Repeat("M", size)
		r := New(Options{Values: []string{regsecretWord}, Mask: mask})
		for _, value := range values {
			realOut := r.Redact(value)
			t.Run(fmt.Sprintf("%d/%.20s", size, value), func(t *testing.T) {
				t.Parallel()
				checkProbeCount(t, r, value, realOut)
			})
		}
	}
}

func checkProbeCount(t *testing.T, r *Redactor, value, realOut string) {
	t.Helper()
	marked := New(Options{Values: []string{regsecretWord}, Mask: "M"})
	masks := strings.Count(marked.Redact(value), "M")
	if strings.Contains(value, regsecretWord) && masks == 0 {
		t.Fatalf("no mask in %.40q", value)
	}
	if len(r.Mask()) > sanitizeJSONMaskMax {
		s := &jsonSanitizer{r: r, left: sanitizeJSONRendered}
		if got := s.fits(value); got != (masks == 0) {
			t.Fatalf("%d masks: fits = %v", masks, got)
		}
		return
	}
	cost := jsonStringLen(realOut)
	if s := (&jsonSanitizer{r: r, left: cost}); !s.fits(value) {
		t.Errorf("does not fit at the exact cost %d of %d masks", cost, masks)
	}
	if s := (&jsonSanitizer{r: r, left: cost - 1}); s.fits(value) {
		t.Errorf("fits one byte under the cost %d of %d masks", cost, masks)
	}
}

// An object whose budget is spent by a member stops at the next key: it is
// dropped, not returned with the members the budget has not reached.
func TestObjectStopsAtTheKeyAfterTheBudgetIsSpent(t *testing.T) {
	t.Parallel()
	s := &jsonSanitizer{r: New(Options{}), left: 2 + 2 + 3 + 3*3 + 1}
	got := s.object(map[string]any{"a": jsonZero, "b": jsonZero, "c": jsonZero})
	if got != nil {
		t.Fatalf("got %v, want the object dropped", got)
	}
}

// A string with no mask in its output takes one probe redaction, not two: with
// a mask over 64 KiB the largest shape allocated 63.9 MiB on Go 1.23.12 against
// the 64 MiB bound, and must keep 10% below it.
//
//nolint:paralleltest // allocation is counted per process
func TestLongMaskStringsTakeOneProbeRedaction(t *testing.T) {
	r := New(Options{Mask: strings.Repeat("M", sanitizeJSONMaskMax+1)})
	data := []byte(wideObject(sanitizeJSONMembers, 5, `"v"`))
	allocated := allocatedBy(func() { r.SanitizeJSON(data) })
	t.Logf("allocated %.1f MiB", float64(allocated)/(1<<20))
	if limit := uint64(57 << 20); allocated > limit {
		t.Fatalf("allocated %.1f MiB, limit %d MiB", float64(allocated)/(1<<20), limit>>20)
	}
}
