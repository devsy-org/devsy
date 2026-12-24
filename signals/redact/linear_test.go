package redact

import (
	"math"
	"testing"
	"time"
)

const (
	// scalingAttempts is how often a ratio is measured before it fails. A
	// loaded machine only has to be quiet for one of them.
	scalingAttempts = 5
	// scalingHeadroom multiplies the ratio of the sizes: linear work passes
	// with a factor of three to spare, quadratic work fails.
	scalingHeadroom = 3
	// scalingFloor keeps a run that is too fast to time from inflating the ratio.
	scalingFloor = time.Millisecond
	// scalingRunLimit ends a run, of either size, that has not finished, so
	// work that grows without bound fails a named test and does not hold the
	// whole package until the test timeout. Linear work takes milliseconds.
	scalingRunLimit = 20 * time.Second
)

type scalingCheck struct {
	name       string
	small, big int
	// measure times one run; nil measures wall-clock time.
	measure func(run func()) time.Duration
}

func wallTime(run func()) time.Duration {
	start := time.Now()
	run()
	return time.Since(start)
}

// requireLinearWork fails when the cost of run grows much faster than its
// size. It compares two sizes measured back to back instead of checking an
// absolute time, so a slow or busy machine slows both runs alike.
func requireLinearWork(t *testing.T, c scalingCheck, run func(size int)) {
	t.Helper()
	if best, ok := scalingRatio(c, run); !ok {
		if math.IsInf(best, 1) {
			t.Fatalf("%s: a run of %d or %d bytes did not finish in %v",
				c.name, c.small, c.big, scalingRunLimit)
		}
		t.Errorf("%s: cost grew %.1fx for a %.0fx larger input, limit %.0fx (best of %d)",
			c.name, best, float64(c.big)/float64(c.small), scalingLimit(c), scalingAttempts)
	}
}

// measureWithin times run and reports false when it has not finished in
// scalingRunLimit. The run goes on in its goroutine until the test binary exits.
func measureWithin(measure func(run func()) time.Duration, run func()) (time.Duration, bool) {
	done := make(chan time.Duration, 1)
	go func() { done <- measure(run) }()
	select {
	case elapsed := <-done:
		return elapsed, true
	case <-time.After(scalingRunLimit):
		return 0, false
	}
}

func scalingLimit(c scalingCheck) float64 {
	return float64(c.big) / float64(c.small) * scalingHeadroom
}

// scalingRatio measures up to scalingAttempts times and stops at the first
// ratio inside the limit. It returns the best ratio seen.
func scalingRatio(c scalingCheck, run func(size int)) (float64, bool) {
	measure := c.measure
	if measure == nil {
		measure = wallTime
	}
	best := math.MaxFloat64
	for range scalingAttempts {
		small, started := measureWithin(measure, func() { run(c.small) })
		if !started {
			return math.Inf(1), false
		}
		small = max(small, scalingFloor)
		big, finished := measureWithin(measure, func() { run(c.big) })
		if !finished {
			return math.Inf(1), false
		}
		ratio := float64(big) / float64(small)
		best = min(best, ratio)
		if ratio <= scalingLimit(c) {
			return best, true
		}
	}
	return best, false
}
