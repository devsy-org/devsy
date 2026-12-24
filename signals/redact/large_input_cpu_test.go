//go:build !race

package redact

import "testing"

// TestLargeInputCPUGrowsLinearly runs serially: CPU time is per process.
//
//nolint:paralleltest // CPU-time measurement is per process
func TestLargeInputCPUGrowsLinearly(t *testing.T) {
	const small, big = 128 << 10, 512 << 10
	r := budgetRedactor()
	inputs := map[int]string{small: fillTo("{\"a\":1}", small), big: fillTo("{\"a\":1}", big)}
	if r.Redact(inputs[big]) == r.Mask() {
		t.Fatal("large fixture took the whole-input fallback")
	}
	requireLinearWork(t, scalingCheck{
		name: "json lines", small: small, big: big, measure: cpuTimer(t),
	}, func(size int) { r.Redact(inputs[size]) })
}
