//go:build !linux && !darwin && !windows

package isolation

func virtualizationProblem() string {
	return "microVMs are not supported on this operating system"
}
