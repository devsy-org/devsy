//go:build !race

package redact

import (
	"strings"
	"testing"
)

//nolint:paralleltest // CPU-time measurement is per process.
func TestBudgetDocumentEdges(t *testing.T) {
	const small, big = 30000, 480000
	r := New(Options{Values: []string{"{{canary:edges}}"}})
	input := func(n int) string { return strings.Repeat("[]", n) + "{{canary:edges}}" }
	requireLinearWork(t, scalingCheck{
		name: "document edges", small: small, big: big, measure: cpuTimer(t),
	}, func(n int) { r.Redact(input(n)) })
}
