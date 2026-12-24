//go:build unix

package redact

import (
	"syscall"
	"testing"
	"time"
)

// processCPU is the user and system CPU time this process has used. Unlike
// wall-clock time it barely moves when other processes load the machine.
func processCPU(t *testing.T) time.Duration {
	t.Helper()
	var usage syscall.Rusage
	if err := syscall.Getrusage(syscall.RUSAGE_SELF, &usage); err != nil {
		t.Fatalf("getrusage: %v", err)
	}
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}
