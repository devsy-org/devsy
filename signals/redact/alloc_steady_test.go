package redact

import "slices"

const steadyRuns = 5

// steadyAllocatedBy returns the median allocation of steadyRuns calls after
// one warm-up call. The warm-up fills the encoder buffer pool, and the median
// drops the runs in which a collection emptied it, so one sample cannot swing
// the figure: the same input allocated 15 to 29 MiB in single runs.
func steadyAllocatedBy(call func()) uint64 {
	call()
	samples := make([]uint64, steadyRuns)
	for i := range samples {
		samples[i] = allocatedBy(call)
	}
	slices.Sort(samples)
	return samples[len(samples)/2]
}
