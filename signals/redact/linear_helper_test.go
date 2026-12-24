package redact

import (
	"testing"
	"time"
)

// opsMeasure counts operations in place of time, so the helper is checked
// without a clock.
func opsMeasure(ops *int64, noisy func(call int) int64) func(func()) time.Duration {
	calls := 0
	return func(run func()) time.Duration {
		*ops = 0
		run()
		calls++
		return time.Duration(*ops+noisy(calls)) * time.Millisecond
	}
}

func TestScalingRatioTellsLinearFromQuadratic(t *testing.T) {
	t.Parallel()
	quiet := func(int) int64 { return 0 }
	for name, tc := range map[string]struct {
		cost  func(size int) int64
		noisy func(call int) int64
		want  bool
	}{
		"linear":    {func(n int) int64 { return int64(n) }, quiet, true},
		"quadratic": {func(n int) int64 { return int64(n) * int64(n) / 100 }, quiet, false},
		"linear with one noisy attempt": {
			func(n int) int64 { return int64(n) },
			func(call int) int64 {
				if call == 2 {
					return 100000
				}
				return 0
			}, true,
		},
		"linear and always noisy": {
			func(n int) int64 { return int64(n) },
			func(call int) int64 {
				if call%2 == 0 {
					return 100000
				}
				return 0
			}, false,
		},
	} {
		var ops int64
		c := scalingCheck{name: name, small: 1000, big: 8000, measure: opsMeasure(&ops, tc.noisy)}
		_, ok := scalingRatio(c, func(size int) { ops = tc.cost(size) })
		if ok != tc.want {
			t.Errorf("%s: within the limit = %v, want %v", name, ok, tc.want)
		}
	}
}
