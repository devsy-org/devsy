//go:build windows

package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

const sentinelAccess = windows.SYNCHRONIZE |
	windows.PROCESS_TERMINATE |
	windows.PROCESS_QUERY_LIMITED_INFORMATION

// windowsSentinelHost keeps every process handle it opens until the sentinel
// exits. An open handle pins the process identity, so a pid that Windows
// reuses afterwards can never be the one that gets terminated.
type windowsSentinelHost struct {
	handles map[int]windows.Handle
}

func newWindowsSentinelHost() *windowsSentinelHost {
	return &windowsSentinelHost{handles: map[int]windows.Handle{}}
}

func newSentinelHost() (sentinelHost, error) { return newWindowsSentinelHost(), nil }

func (h *windowsSentinelHost) open(pid int) (windows.Handle, error) {
	if handle, ok := h.handles[pid]; ok {
		return handle, nil
	}
	handle, err := windows.OpenProcess(sentinelAccess, false, uint32(pid))
	if err != nil {
		return 0, err
	}
	h.handles[pid] = handle
	return handle, nil
}

func (h *windowsSentinelHost) WaitForExit(pid int, timeout time.Duration) (bool, error) {
	handle, err := h.open(pid)
	if errors.Is(err, windows.ERROR_INVALID_PARAMETER) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	event, err := windows.WaitForSingleObject(handle, uint32(timeout.Milliseconds()))
	switch event {
	case windows.WAIT_OBJECT_0:
		return true, nil
	case uint32(windows.WAIT_TIMEOUT):
		return false, nil
	}
	return false, err
}

func (h *windowsSentinelHost) Descendants(root int) []procEntry {
	return collectDescendants(root, snapshotProcesses(), h.identify)
}

// Kill terminates through the handle opened while the tree was collected, so
// it never reopens a bare pid.
func (h *windowsSentinelHost) Kill(pid int) error {
	handle, ok := h.handles[pid]
	if !ok {
		return fmt.Errorf("pid %d was not captured with the tree", pid)
	}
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

func (h *windowsSentinelHost) identify(pid int) (procIdentity, bool) {
	handle, err := h.open(pid)
	if err != nil {
		return procIdentity{}, false
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil {
		return procIdentity{}, false
	}
	var info windows.PROCESS_BASIC_INFORMATION
	err = windows.NtQueryInformationProcess(
		handle,
		windows.ProcessBasicInformation,
		unsafe.Pointer(&info),
		uint32(unsafe.Sizeof(info)),
		nil,
	)
	if err != nil {
		return procIdentity{}, false
	}
	return procIdentity{
		Start:  time.Unix(0, created.Nanoseconds()),
		Parent: int(info.InheritedFromUniqueProcessId),
	}, true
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
