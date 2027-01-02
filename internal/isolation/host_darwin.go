package isolation

import (
	"runtime"

	"golang.org/x/sys/unix"
)

func virtualizationProblem() string {
	if runtime.GOARCH != "arm64" {
		return "microVMs on macOS need a Mac with Apple silicon"
	}
	supported, err := unix.SysctlUint32("kern.hv_support")
	if err != nil {
		return "read kern.hv_support: " + err.Error()
	}
	if supported != 1 {
		return "macOS reports no hypervisor support on this machine"
	}
	return ""
}
