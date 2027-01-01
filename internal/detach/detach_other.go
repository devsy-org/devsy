//go:build !windows

package detach

import (
	"os/exec"
	"syscall"
)

func Configure(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

func StartOutsideJob(build func() *exec.Cmd) (*exec.Cmd, error) {
	cmd := build()
	Configure(cmd)
	err := cmd.Start()
	return cmd, err
}
