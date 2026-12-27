//go:build windows

package workspace

import "os"

func sessionEndSignals() []os.Signal {
	return []os.Signal{os.Interrupt}
}
