package redact

import (
	"encoding/json"
	"runtime"
	"strings"
	"testing"
)

func sanitizedText(t *testing.T, r *Redactor, input string) string {
	t.Helper()
	out, err := json.Marshal(r.SanitizeJSON([]byte(input)))
	if err != nil {
		t.Fatal(err)
	}
	return string(out)
}

func TestSanitizeJSONNormalInputsAreUnchanged(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"sekret-val-1"}})
	masked := `"` + r.Mask() + `"`
	list := `{"a":1,"list":[1,"two",null,true],"` + "pass" + `word":`
	cases := map[string]string{
		list + `"x"}`:                                 list + masked + `}`,
		`{"k":"has sekret-val-1 inside"}`:             `{"k":` + masked + `}`,
		`{"k":"ghp_` + strings.Repeat("a", 36) + `"}`: `{"k":` + masked + `}`,
		`[{"a":{"b":[1,2,{"c":"d"}]}}]`:               `[{"a":{"b":[1,2,{"c":"d"}]}}]`,
		`"plain"`:                                     `"plain"`,
		`12`:                                          `12`,
		`{`:                                           masked,
		``:                                            masked,
		`{"a":1} x`:                                   masked,
	}
	for input, want := range cases {
		if got := sanitizedText(t, r, input); got != want {
			t.Errorf("SanitizeJSON(%.60q) = %s, want %s", input, got, want)
		}
	}
}

func TestSanitizeJSONInputCap(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	prefix, suffix := `{"k":"`, `"}`
	atCap := prefix + strings.Repeat("a", sanitizeJSONMax-len(prefix)-len(suffix)) + suffix
	if len(atCap) != sanitizeJSONMax {
		t.Fatalf("test input is %d bytes", len(atCap))
	}
	if _, ok := r.SanitizeJSON([]byte(atCap)).(map[string]any); !ok {
		t.Fatal("a document of exactly the cap was not processed")
	}
	if got := r.SanitizeJSON([]byte(atCap + " ")); got != overSizeMarker {
		t.Fatalf("a document one byte over the cap gave %.60v", got)
	}
}

func TestSanitizeJSONBudgets(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	array := func(n int) string { return "[" + strings.TrimSuffix(strings.Repeat("1,", n), ",") + "]" }
	nest := func(n int) string { return strings.Repeat("[", n) + strings.Repeat("]", n) }
	tests := map[string]struct {
		input string
		kept  bool
	}{
		"nodes at the budget":   {array(sanitizeJSONNodes), true},
		"nodes over the budget": {array(sanitizeJSONNodes + 1), false},
		"depth at the budget":   {nest(sanitizeJSONDepth), true},
		"depth over the budget": {nest(sanitizeJSONDepth + 1), false},
		"commas in a string":    {`{"k":"` + strings.Repeat(",[{", 80000) + `"}`, true},
		"escaped quote in string": {
			`{"k":"\"` + strings.Repeat("[", 2*sanitizeJSONDepth) + `"}`,
			true,
		},
		"object nodes over budget": {
			"{" + strings.Repeat(`"a":1,`, sanitizeJSONNodes) + `"b":1}`,
			false,
		},
	}
	for name, tc := range tests {
		got := r.SanitizeJSON([]byte(tc.input))
		if kept := got != r.Mask() && !isLimitMarker(got); kept != tc.kept {
			t.Errorf("%s: processed = %v, want %v", name, kept, tc.kept)
		}
	}
}

// A document over the cap costs a length check, however large it is.
// AllocsPerRun cannot run in a parallel test.
//
//nolint:paralleltest // testing.AllocsPerRun cannot run in a parallel test
func TestSanitizeJSONOverCapIsConstantWork(t *testing.T) {
	r := New(Options{})
	small := []byte(array1s(sanitizeJSONMax + 2))
	big := []byte(array1s(16 << 20))
	for name, data := range map[string][]byte{"just over": small, "16 MiB": big} {
		if got := r.SanitizeJSON(data); got != overSizeMarker {
			t.Errorf("%s: result %.60v, want the size marker", name, got)
		}
		if allocs := testing.AllocsPerRun(3, func() { r.SanitizeJSON(data) }); allocs > 2 {
			t.Errorf("%s: %v allocations per call", name, allocs)
		}
	}
}

func array1s(size int) string { return "[" + strings.Repeat("1,", size/2) + "1]" }

func allocatedBy(call func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	call()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// The densest allowed array allocates at most sanitizeJSONFactor bytes per
// input byte, and an array of small objects stays under sanitizeJSONBytes.
// TotalAlloc is process wide, so the test runs serially.
//
//nolint:paralleltest // allocation counters are per process
func TestSanitizeJSONAllocationFactor(t *testing.T) {
	r := New(Options{})
	dense := []byte("[" + strings.Repeat("1,", sanitizeJSONNodes-1) + "1]")
	objects := []byte("[" + strings.Repeat(`{"a":1},`, sanitizeJSONMembers-1) + "1]")
	for name, input := range map[string][]byte{"dense array": dense, "array of objects": objects} {
		allocated := allocatedBy(func() { r.SanitizeJSON(input) })
		factor := float64(allocated) / float64(len(input))
		t.Logf(
			"%s: %d input bytes, %d allocated, %.0f per input byte",
			name,
			len(input),
			allocated,
			factor,
		)
		if allocated > sanitizeJSONBytes {
			t.Errorf("%s: %d bytes allocated, limit %d", name, allocated, sanitizeJSONBytes)
		}
	}
	if factor := float64(
		allocatedBy(func() { r.SanitizeJSON(dense) }),
	) / float64(
		len(dense),
	); factor > sanitizeJSONFactor {
		t.Errorf("dense array factor %.0f, limit %d", factor, sanitizeJSONFactor)
	}
}

func isLimitMarker(got any) bool {
	text, ok := got.(string)
	return ok && strings.HasPrefix(text, "[value withheld: ") &&
		strings.HasSuffix(text, " sanitize limit]")
}
