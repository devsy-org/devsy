//go:build !race

package redact

import (
	"os"
	"testing"
	"time"
)

const (
	mibBudget = 100 * time.Millisecond
	// budgetEnv turns on the throughput check, which needs a quiet machine.
	budgetEnv = "DEVSY_REDACT_BUDGET"
)

// cpuTimer measures the CPU time of a run, which barely moves when other
// processes load the machine.
func cpuTimer(t *testing.T) func(run func()) time.Duration {
	t.Helper()
	return func(run func()) time.Duration {
		start := processCPU(t)
		run()
		return processCPU(t) - start
	}
}

func bestCPU(t *testing.T, n int, run func()) time.Duration {
	t.Helper()
	best := time.Duration(1<<63 - 1)
	for range n {
		start := processCPU(t)
		run()
		best = min(best, processCPU(t)-start)
	}
	return best
}

// TestBudgetMixedMiB checks 100 ms of CPU per MiB of mixed text. It runs only
// when DEVSY_REDACT_BUDGET=1.
//
//nolint:paralleltest // CPU-time measurement is per process
func TestBudgetMixedMiB(t *testing.T) {
	if os.Getenv(budgetEnv) != "1" {
		t.Skipf("set %s=1 to run the throughput check", budgetEnv)
	}
	r, input := budgetRedactor(), mixedText()
	perMiB := bestCPU(t, 5, func() { r.Redact(input) })
	t.Logf("Redact mixed 1 MiB: cpu %v, %.1f MiB/s", perMiB, 1/perMiB.Seconds())
	if perMiB > mibBudget {
		t.Errorf("Redact used %v CPU per MiB, budget %v", perMiB, mibBudget)
	}
}
