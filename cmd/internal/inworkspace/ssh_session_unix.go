//go:build !windows

package inworkspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func spawnSessionHost() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	//nolint:gosec // G204: re-runs this program with its own arguments
	host := exec.CommandContext(context.Background(), exe, sessionHostArgs(os.Args[1:])...)
	host.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := host.Start(); err != nil {
		return err
	}
	return host.Process.Release()
}

func verifyPrivateDir(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	private := ok && info.IsDir() && int(stat.Uid) == os.Geteuid() &&
		info.Mode().Perm() == sessionDirMode
	if !private {
		return fmt.Errorf("session directory %s is not a private directory of this user", dir)
	}
	return nil
}
