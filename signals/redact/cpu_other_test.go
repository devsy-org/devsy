//go:build !unix

package redact

import (
	"testing"
	"time"
)

func processCPU(t *testing.T) time.Duration {
	t.Helper()
	t.Skip("process CPU time is measured on unix only")
	return 0
}
