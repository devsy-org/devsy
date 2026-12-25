package redact

import (
	"fmt"
	"strings"
	"testing"
)

const nearLimitRuns = 5

// nearLimitDoc is a JSON string that holds the document
// {"k":"<hits x password=x ><z padding>","note":"pad \u0021 tail"}, wrapped in
// levels rounds of string encoding, with the padding set so the input is
// exactly sanitizeJSONMax bytes: the largest input SanitizeJSON takes.
func nearLimitDoc(t *testing.T, levels int) []byte {
	t.Helper()
	build := func(pad int) string {
		body := strings.Repeat("password=x ", 2754) + strings.Repeat("z", pad)
		doc := `{"k":` + mustMarshalString(t, body) + `,"note":"pad \u0021 tail"}`
		for range levels {
			doc = mustMarshalString(t, doc)
		}
		return doc
	}
	pad := sanitizeJSONMax - len(build(0))
	if doc := build(pad); len(doc) == sanitizeJSONMax {
		return []byte(doc)
	}
	t.Fatalf("no padding gives %d bytes at %d levels", sanitizeJSONMax, levels)
	return nil
}

// nearLimitShapes are masks on both sides of sanitizeJSONDirectMask, of a
// byte JSON escapes to a short escape and of one it escapes to six bytes, with
// a registered value that is a probe byte and one that is not.
func nearLimitShapes() []nestedShape {
	var shapes []nestedShape
	for _, unit := range []string{"<", "\""} {
		for _, n := range []int{sanitizeJSONDirectMask - 1, sanitizeJSONDirectMask, sanitizeJSONDirectMask + 1} {
			for _, value := range []string{"!", nestedSecret} {
				shapes = append(shapes, nestedShape{
					fmt.Sprintf("mask %d x %s, value %s", n, unit, value),
					strings.Repeat(unit, n),
					[]string{value},
				})
			}
		}
	}
	return shapes
}

// An input at the size limit, nested one to four rounds deep, stays under
// sanitizeJSONNestedBytes for every mask. TotalAlloc is process wide, so the
// test runs serially.
//
//nolint:paralleltest // allocation counters are per process
func TestNearLimitNestedDocumentsStayUnderTheDocumentedBound(t *testing.T) {
	if raceEnabled {
		t.Skip("race instrumentation adds allocation, so the figure does not compare")
	}
	for _, shape := range nearLimitShapes() {
		r := New(Options{Values: shape.values, Mask: shape.mask})
		for levels := 1; levels <= 4; levels++ {
			data := nearLimitDoc(t, levels)
			var worst uint64
			for range nearLimitRuns {
				worst = max(worst, allocatedBy(func() { r.SanitizeJSON(data) }))
			}
			t.Logf("%s, %d levels, %d input bytes: %.1f MiB", shape.name, levels, len(data),
				float64(worst)/(1<<20))
			if worst > sanitizeJSONNestedBytes {
				t.Errorf("%s, %d levels: %d bytes allocated, bound %d",
					shape.name, levels, worst, uint64(sanitizeJSONNestedBytes))
			}
		}
	}
}
