package redact

import (
	"fmt"
	"strings"
	"testing"
)

const wideObjectBytes = 32 << 20

// wideObject is an object of n members with distinct keys keyLen bytes long.
func wideObject(n, keyLen int, value string) string {
	var b strings.Builder
	b.WriteByte('{')
	for i := range n {
		if i > 0 {
			b.WriteByte(',')
		}
		key := fmt.Sprintf("%0*d", keyLen, i)
		b.WriteString(`"` + key[len(key)-keyLen:] + `":` + value)
	}
	b.WriteByte('}')
	return b.String()
}

func registeredValues(n int) []string {
	values := make([]string, n)
	for i := range values {
		values[i] = fmt.Sprintf("regval-%05d-xyz", i)
	}
	return values
}

func TestSanitizeJSONMemberBudget(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	nested := "[" + strings.Repeat(`{"a":1,"b":2},`, sanitizeJSONMembers/2+1) + "1]"
	tests := map[string]struct {
		input string
		kept  bool
	}{
		"members at the budget": {wideObject(sanitizeJSONMembers, 5, "1"), true},
		"members over the budget": {
			wideObject(sanitizeJSONMembers+1, 5, "1"),
			false,
		},
		"members of nested objects count together": {nested, false},
		"colons in strings are not members": {
			"[" + strings.Repeat(`"a:b:c",`, 20000) + `1]`, true,
		},
		"wide array is not members": {array1s(100000), true},
	}
	for name, tc := range tests {
		got := r.SanitizeJSON([]byte(tc.input))
		if kept := got != r.Mask() && !isLimitMarker(got); kept != tc.kept {
			t.Errorf("%s: processed = %v, want %v", name, kept, tc.kept)
		}
	}
}

func escapedString(unit string) string {
	return `"` + strings.Repeat(unit, (sanitizeJSONMax-2)/len(unit)) + `"`
}

// Every shape the budgets allow stays under sanitizeJSONFactor bytes for each
// input byte and under sanitizeJSONBytes in all, with no registered values
// and with 20,000; a wide object stays under wideObjectBytes. TotalAlloc is
// process wide, so the test runs serially.
//
//nolint:paralleltest // allocation counters are per process
func TestSanitizeJSONShapesStayUnderTheBound(t *testing.T) {
	if raceEnabled {
		t.Skip("race instrumentation adds allocation, so the figure does not compare")
	}
	shapes := map[string]string{
		"object 5-byte keys":     wideObject(sanitizeJSONMembers, 5, "1"),
		"object string value":    wideObject(sanitizeJSONMembers, 5, `"v"`),
		"object 10-byte keys":    wideObject(sanitizeJSONMembers, 10, "1"),
		"object 1000-byte":       wideObject(200, 1000, "1"),
		"nested objects":         wideObject(sanitizeJSONMembers/2, 5, `{"a":1}`),
		"array of small objects": "[" + strings.Repeat(`{"a":1},`, sanitizeJSONMembers-1) + "1]",
		"array of strings":       "[" + strings.Repeat(`"a",`, sanitizeJSONNodes-2) + `"a"]`,
		"dense array":            "[" + strings.Repeat("1,", sanitizeJSONNodes-1) + "1]",
		"string of <":            escapedString("<"),
		"string of &<>":          escapedString("&<>"),
		"string of quotes":       escapedString(`\\"`),
		"string non-ASCII":       escapedString("\u00e9"),
	}
	for _, registered := range []int{0, 20000} {
		r := New(Options{Values: registeredValues(registered)})
		for name, input := range shapes {
			data := []byte(input)
			allocated := steadyAllocatedBy(func() { r.SanitizeJSON(data) })
			factor := float64(allocated) / float64(len(data))
			t.Logf("%d registered, %s: %d input bytes, %d allocated, %.0f per input byte",
				registered, name, len(data), allocated, factor)
			limit := uint64(sanitizeJSONBytes)
			if strings.HasPrefix(name, "object") || name == "nested objects" {
				limit = wideObjectBytes
			}
			if allocated > limit || factor > sanitizeJSONFactor {
				t.Errorf(
					"%d registered, %s: %d bytes, factor %.0f",
					registered,
					name,
					allocated,
					factor,
				)
			}
		}
	}
}
