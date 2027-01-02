package isolation

import "runtime"

type Host struct {
	OS     string `json:"os"`
	Arch   string `json:"arch"`
	Ready  bool   `json:"ready"`
	Reason string `json:"reason,omitempty"`
}

func CheckHost() Host {
	host := Host{OS: runtime.GOOS, Arch: runtime.GOARCH}
	host.Reason = virtualizationProblem()
	host.Ready = host.Reason == ""
	return host
}
