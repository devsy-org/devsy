//go:build !windows

package workspace

import (
	"os"
	"syscall"
)

func sessionEndSignals() []os.Signal {
	return []os.Signal{syscall.SIGHUP, syscall.SIGTERM, os.Interrupt}
}
