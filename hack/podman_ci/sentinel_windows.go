//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

type windowsSentinelHost struct{}

func newSentinelHost() (sentinelHost, error) { return windowsSentinelHost{}, nil }

func (windowsSentinelHost) WaitForExit(pid int, timeout time.Duration) (bool, error) {
	handle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	event, err := windows.WaitForSingleObject(handle, uint32(timeout.Milliseconds()))
	switch event {
	case windows.WAIT_OBJECT_0:
		return true, nil
	case uint32(windows.WAIT_TIMEOUT):
		return false, nil
	}
	return false, err
}

func (windowsSentinelHost) Descendants(root int) []procEntry {
	return collectDescendants(root, snapshotProcesses(), processStartTime)
}

func (windowsSentinelHost) Kill(pid int) error {
	handle, err := windows.OpenProcess(windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return err
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	return windows.TerminateProcess(handle, sentinelExitCode)
}

func snapshotProcesses() []snapProc {
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer func() { _ = windows.CloseHandle(snapshot) }()
	entry := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	var rows []snapProc
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		rows = append(rows, snapProc{
			PID:       int(entry.ProcessID),
			ParentPID: int(entry.ParentProcessID),
			Name:      windows.UTF16ToString(entry.ExeFile[:]),
		})
	}
	return rows
}

func processStartTime(pid int) (time.Time, bool) {
	handle, err := windows.OpenProcess(
		windows.PROCESS_QUERY_LIMITED_INFORMATION,
		false,
		uint32(pid),
	)
	if err != nil {
		return time.Time{}, false
	}
	defer func() { _ = windows.CloseHandle(handle) }()
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		return time.Time{}, false
	}
	return time.Unix(0, created.Nanoseconds()), true
}

// startSentinel runs the sentinel detached from this step and from its job
// object, with no inherited handles, so it outlives a stalled setup and never
// keeps the step's output pipes open after setup exits.
func startSentinel(cfg SetupConfig, log *Logger) {
	if !sentinelEnabled(os.Getenv) {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		log.Printf("[podman-sentinel] not armed: %v", err)
		return
	}
	args := sentinelArgs(cfg, os.Getpid(), os.Getenv("RUNNER_TEMP"))
	flags := uint32(windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS)
	err = spawnDetached(exe, args, flags|windows.CREATE_BREAKAWAY_FROM_JOB)
	if err != nil {
		err = spawnDetached(exe, args, flags)
	}
	if err != nil {
		log.Printf("[podman-sentinel] not armed: %v", err)
		return
	}
	log.Printf(
		"[podman-sentinel] armed pid=%d deadline=%s",
		os.Getpid(),
		cfg.BootstrapTimeout+sentinelMargin,
	)
}

func spawnDetached(exe string, args []string, flags uint32) error {
	cmd := exec.Command(exe, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: flags, HideWindow: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}
