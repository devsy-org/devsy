package redact

import (
	"strings"
	"testing"
)

//nolint:paralleltest // allocation counters are per process
func TestRedactFieldBoundsLargeEscapedValues(t *testing.T) {
	if raceEnabled {
		t.Skip("race instrumentation changes allocation volume")
	}
	const allocationLimit = 64 << 10
	r := New(Options{Values: []string{largeCanary}, Mask: "masked"})
	for _, size := range []int{1<<20 + 1, 16 << 20} {
		input := strings.Repeat("<", size)
		var got string
		allocated := allocatedBy(func() { got = r.RedactField("message", input) })
		if got != r.Mask() {
			t.Errorf("%d-byte field did not return one mask", size)
		}
		t.Logf("%d-byte field: %d bytes allocated", size, allocated)
		if allocated > allocationLimit {
			t.Errorf("%d-byte field allocated %d bytes, limit %d", size, allocated, allocationLimit)
		}
	}
}
