package redact

import (
	"fmt"
	"strings"
	"testing"
)

type worstShape struct {
	name string
	mask int
	reg  int
	doc  string
}

// The inputs that allocated the most in a search over shapes, masks of 1 to
// 65,537 bytes and 0 or 20,000 registered values: every one is a string of
// masks near the 4 MiB output cap, so the cost follows the rendered output.
func worstShapes() []worstShape {
	pw := spanUnit
	members := make([]string, 8)
	for i := range members {
		members[i] = fmt.Sprintf(`"k%d":"%s"`, i, strings.Repeat(pw, 2875))
	}
	return []worstShape{
		{
			"control escapes, mask 250",
			250,
			20000,
			`"` + strings.Repeat(`\u0001password=x `, (sanitizeJSONMax-4)/17) + `"`,
		},
		{
			"html escapes, mask 169",
			169,
			20000,
			`"` + strings.Repeat("<password=x ", (sanitizeJSONMax-4)/12) + `"`,
		},
		{
			"two members, mask 1000",
			1000,
			20000,
			`{"a":"` + strings.Repeat(pw, 4000) + `","b":"` + strings.Repeat("&", 20000) + `"}`,
		},
		{"eight members, mask 170", 170, 0, "{" + strings.Join(members, ",") + "}"},
	}
}

// The shapes below stay under sanitizeJSONWorstBytes, the most one run
// allocated on Go 1.23.12 (147.7 MiB) plus about 2%. The limit is a check on
// these shapes, not a bound on every call.
//
//nolint:paralleltest // allocation is counted per process
func TestWorstShapesStayUnderTheDocumentedBound(t *testing.T) {
	if raceEnabled {
		t.Skip("race instrumentation adds allocation, so the figure does not compare")
	}
	for _, shape := range worstShapes() {
		values := make([]string, shape.reg)
		for i := range values {
			values[i] = fmt.Sprintf("v%05dzz", i)
		}
		r := New(Options{Values: values, Mask: strings.Repeat("M", shape.mask)})
		data := []byte(shape.doc)
		worst := steadyAllocatedBy(func() { r.SanitizeJSON(data) })
		t.Logf("%s: %.1f MiB", shape.name, float64(worst)/(1<<20))
		if worst > sanitizeJSONWorstBytes {
			t.Errorf("%s: %d bytes allocated, bound %d", shape.name, worst, sanitizeJSONWorstBytes)
		}
	}
}
