//go:build windows

package main

import (
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func startFixture(t *testing.T, mode string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run=^TestRunnerProcessFixture$")
	cmd.Env = append(os.Environ(), "DEVSY_PODMAN_PROCESS_HELPER="+mode)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	return cmd
}

func waitForChildPID(t *testing.T, pidFile string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if data, err := os.ReadFile(pidFile); err == nil {
			if pid, convErr := strconv.Atoi(string(data)); convErr == nil {
				return pid
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("fixture parent did not publish its child pid")
	return 0
}

func TestSentinelStopsTheHungTreeAndNothingElse(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	t.Setenv("DEVSY_PODMAN_CHILD_PID_FILE", pidFile)
	parent := startFixture(t, "parent")
	bystander := startFixture(t, "child")
	childPID := waitForChildPID(t, pidFile)

	host := newWindowsSentinelHost()
	watcher := &sentinel{
		host:   host,
		runner: &sentinelRunnerFake{result: sentinelOK("")},
		files:  &summaryFS{},
		log:    &Logger{Out: io.Discard},
		cfg: sentinelConfig{
			ParentPID:    parent.Process.Pid,
			Deadline:     300 * time.Millisecond,
			EvidencePath: filepath.Join(t.TempDir(), "evidence.log"),
		},
	}

	if code := watcher.run(); code != sentinelExitCode {
		t.Fatalf("run() = %d, want %d", code, sentinelExitCode)
	}
	for name, pid := range map[string]int{"parent": parent.Process.Pid, "child": childPID} {
		if gone, err := host.WaitForExit(pid, 5*time.Second); err != nil || !gone {
			t.Errorf("%s (pid %d) still running after the sentinel fired: %v", name, pid, err)
		}
	}
	if gone, _ := host.WaitForExit(bystander.Process.Pid, 200*time.Millisecond); gone {
		t.Error("sentinel stopped a process outside the hung tree")
	}
}

func TestSentinelWaitForExitSeesAnExitedProcess(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run=^$")
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	if gone, err := newWindowsSentinelHost().WaitForExit(
		cmd.Process.Pid,
		time.Second,
	); err != nil ||
		!gone {
		t.Fatalf("WaitForExit = %t, %v; want true", gone, err)
	}
}
