//go:build !windows

package agenttask

import (
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
)

func processStart(pid int) string {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		if syscall.Kill(pid, 0) == nil {
			return "alive"
		}
		return ""
	}
	_, rest, found := strings.CutLast(string(raw), ")")
	if !found {
		return ""
	}
	fields := strings.Fields(rest)
	if len(fields) < 20 || fields[0] == "Z" {
		return ""
	}
	return fields[19]
}

func selfStart() string {
	if start := processStart(os.Getpid()); start != "" {
		return start
	}
	return "alive"
}

func detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func signalGroup(pid int, sig syscall.Signal) {
	_ = syscall.Kill(-pid, sig)
}

func terminate(pid int) error {
	return syscall.Kill(pid, syscall.SIGTERM)
}

func lockFileExclusive(f *os.File) error {
	return syscall.Flock(int(f.Fd()), syscall.LOCK_EX) // #nosec G115 -- a file descriptor
}

var stopSignals = []os.Signal{syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP}

const (
	softSignal = syscall.SIGTERM
	hardSignal = syscall.SIGKILL
)
