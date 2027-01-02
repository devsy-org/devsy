package isolation

import (
	"errors"
	"io/fs"
	"os"
	"regexp"
	"runtime"
)

const (
	kvmDevice = "/dev/kvm"
	cpuInfo   = "/proc/cpuinfo"
)

var virtualizationFlag = regexp.MustCompile(`(?m)^flags\s*:.*\s(vmx|svm)(\s|$)`)

func virtualizationProblem() string {
	device, err := os.OpenFile(kvmDevice, os.O_RDWR, 0)
	if err == nil {
		_ = device.Close()
		return ""
	}
	info, _ := os.ReadFile(cpuInfo)
	return kvmProblem(err, runtime.GOARCH, info)
}

func kvmProblem(err error, arch string, info []byte) string {
	switch {
	case errors.Is(err, fs.ErrPermission):
		return "your user cannot open " + kvmDevice +
			"; run 'sudo usermod -aG kvm $USER', then sign in again"
	case !errors.Is(err, fs.ErrNotExist):
		return "open " + kvmDevice + ": " + err.Error()
	case arch == "amd64" && len(info) > 0 && !virtualizationFlag.Match(info):
		return "this machine offers no hardware virtualization; on a virtual or cloud " +
			"server turn on nested virtualization, or use a bare-metal server"
	default:
		return kvmDevice + " is missing; load the kvm kernel module and check that " +
			"virtualization is turned on in the firmware"
	}
}
