//go:build windows

package detach

import (
	"errors"
	"os/exec"
	"syscall"

	"golang.org/x/sys/windows"
)

func Configure(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{
		CreationFlags: windows.DETACHED_PROCESS | windows.CREATE_NEW_PROCESS_GROUP,
	}
}

func StartOutsideJob(build func() *exec.Cmd) (*exec.Cmd, error) {
	cmd := build()
	Configure(cmd)
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_BREAKAWAY_FROM_JOB
	err := cmd.Start()
	if !errors.Is(err, windows.ERROR_ACCESS_DENIED) {
		return cmd, err
	}
	cmd = build()
	Configure(cmd)
	return cmd, cmd.Start()
}
