package isolation

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

const hypervisorPresent = 0

func virtualizationProblem() string {
	const fix = "turn on the Windows feature 'Windows Hypervisor Platform' and restart"
	capability := windows.NewLazySystemDLL("WinHvPlatform.dll").NewProc("WHvGetCapability")
	if err := capability.Find(); err != nil {
		return "Windows Hypervisor Platform is not available; " + fix
	}
	var present, written uint32
	result, _, _ := capability.Call(
		uintptr(hypervisorPresent),
		uintptr(unsafe.Pointer(&present)), // #nosec G103 -- output buffer of a Windows API
		unsafe.Sizeof(present),
		uintptr(unsafe.Pointer(&written)), // #nosec G103 -- output buffer of a Windows API
	)
	if result != 0 || present == 0 {
		return "no hypervisor is running; " + fix
	}
	return ""
}
