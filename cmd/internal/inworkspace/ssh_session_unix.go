//go:build !windows

package inworkspace

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"golang.org/x/sys/unix"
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

func notifyEviction(evictions chan<- os.Signal) {
	signal.Notify(evictions, syscall.SIGUSR1)
}

func hangUpSessionProcesses() {
	self := os.Getpid()
	session, err := unix.Getsid(self)
	if err != nil || session != self {
		return
	}
	stats, err := filepath.Glob("/proc/[0-9]*/stat")
	if err != nil {
		return
	}
	for _, stat := range stats {
		pid, member := sessionMember(stat, session)
		if !member || pid == self {
			continue
		}
		_ = syscall.Kill(pid, syscall.SIGHUP)
	}
}

func sessionMember(statPath string, session int) (pid int, member bool) {
	pid, err := strconv.Atoi(filepath.Base(filepath.Dir(statPath)))
	if err != nil {
		return 0, false
	}
	//nolint:gosec // G304: a /proc path built from a numeric directory name
	raw, err := os.ReadFile(statPath)
	if err != nil {
		return 0, false
	}
	return pid, statSession(string(raw)) == session
}

func statSession(stat string) int {
	_, rest, found := strings.CutLast(stat, ")")
	if !found {
		return -1
	}
	fields := strings.Fields(rest)
	const sessionField = 3
	if len(fields) <= sessionField {
		return -1
	}
	session, err := strconv.Atoi(fields[sessionField])
	if err != nil {
		return -1
	}
	return session
}
