//go:build windows

package command

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"unsafe"

	"github.com/devsy-org/devsy/pkg/config"
	"golang.org/x/sys/windows"
)

const (
	helperEnvMarker         = "DEVSY_TEST_HELPER_PROCESS"
	helperEnvPIDFile        = "DEVSY_TEST_HELPER_PIDFILE"
	helperEnvChildPIDFile   = "DEVSY_TEST_HELPER_CHILD_PIDFILE"
	helperEnvWaitFile       = "DEVSY_TEST_HELPER_WAIT_FILE"
	helperEnvExitAfterSpawn = "DEVSY_TEST_HELPER_EXIT_AFTER_SPAWN"
	helperEnvExitCode       = "DEVSY_TEST_HELPER_EXIT_CODE"
	helperEnvCheckJob       = "DEVSY_TEST_HELPER_CHECK_JOB"
)

var procIsProcessInJob = windows.NewLazySystemDLL("kernel32.dll").NewProc("IsProcessInJob")

// TestHelperProcess is not a test; every helper process re-executes the test
// binary into it.
func TestHelperProcess(t *testing.T) {
	if os.Getenv(helperEnvMarker) != "1" {
		return
	}
	if exitCode := os.Getenv(helperEnvExitCode); exitCode != "" {
		code, err := strconv.Atoi(exitCode)
		if err != nil {
			os.Exit(2)
		}
		os.Exit(code)
	}
	if jobResult := os.Getenv(helperEnvCheckJob); jobResult != "" {
		inJob, err := currentProcessInJob()
		if err != nil {
			os.Exit(3)
		}
		if err := os.WriteFile(jobResult, []byte(strconv.FormatBool(inJob)), 0o600); err != nil {
			os.Exit(4)
		}
	}
	if waitFile := os.Getenv(helperEnvWaitFile); waitFile != "" {
		for {
			if _, err := os.Stat(waitFile); err == nil {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	if pidFile := os.Getenv(helperEnvPIDFile); pidFile != "" {
		child := exec.Command(os.Args[0], "-test.run", "TestHelperProcess")
		child.Env = helperEnv(helperEnvMarker + "=1")
		if grandchildPIDFile := os.Getenv(helperEnvChildPIDFile); grandchildPIDFile != "" {
			child.Env = append(child.Env,
				helperEnvPIDFile+"="+grandchildPIDFile,
				helperEnvExitAfterSpawn+"=1",
			)
		}
		if err := child.Start(); err != nil {
			os.Exit(1)
		}
		if err := os.WriteFile(
			pidFile,
			[]byte(strconv.Itoa(child.Process.Pid)),
			0o600,
		); err != nil {
			os.Exit(1)
		}
		if os.Getenv(helperEnvExitAfterSpawn) == "1" {
			os.Exit(0)
		}
	}
	for {
		time.Sleep(time.Hour)
	}
}

// helperEnv strips helper markers from the inherited environment; Windows
// process creation needs the rest (e.g. SYSTEMROOT) intact.
func helperEnv(extra ...string) []string {
	env := []string{}
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(key, "DEVSY_TEST_HELPER_") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, extra...)
}

func startHelper(t *testing.T, extraEnv ...string) *exec.Cmd {
	t.Helper()
	cmd := exec.Command(os.Args[0], "-test.run", "TestHelperProcess")
	cmd.Env = helperEnv(append([]string{helperEnvMarker + "=1"}, extraEnv...)...)
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	return cmd
}

func assertRunning(t *testing.T, pid int) {
	t.Helper()
	running, err := isRunning(strconv.Itoa(pid))
	if err != nil {
		t.Fatalf("isRunning(%d): %v", pid, err)
	}
	if !running {
		t.Fatalf("isRunning(%d) = false, want true", pid)
	}
}

func TestIsDevsyImage(t *testing.T) {
	for image, want := range map[string]bool{
		`C:\Program Files\Devsy\devsy.exe`:               true,
		`C:\Program Files\Devsy\devsy.EXE`:               true,
		`C:\Users\me\bin\devsy-1.19.0-windows-amd64.exe`: true,
		`C:\Windows\System32\notepad.exe`:                false,
		`C:\Users\me\devsync.exe`:                        false,
		"":                                               false,
	} {
		if got := isDevsyImage(image); got != want {
			t.Errorf("isDevsyImage(%q) = %t, want %t", image, got, want)
		}
	}
}

func TestTerminateLegacyRefWithoutIdentityRefusesForeignProcess(t *testing.T) {
	helper := startHelper(t)
	ref := ProcessRef{PID: helper.Process.Pid, TreeKind: ProcessTreeLegacyPID}

	err := terminateLegacyRefWithoutIdentity(ref)
	if err == nil {
		t.Fatal("terminateLegacyRefWithoutIdentity = nil for a non-Devsy process")
	}
	if !strings.Contains(err.Error(), "refusing to terminate") {
		t.Fatalf("terminateLegacyRefWithoutIdentity error = %v, want a refusal", err)
	}
	assertRunning(t, helper.Process.Pid)
}

func TestTerminateLegacyRefWithoutIdentityEndsDevsyTree(t *testing.T) {
	dir := t.TempDir()
	t.Setenv(config.EnvHome, dir)
	source, err := os.Open(os.Args[0]) // #nosec G304 -- current test binary
	if err != nil {
		t.Fatalf("open test binary: %v", err)
	}
	defer func() { _ = source.Close() }()
	path := filepath.Join(dir, "devsy.exe")
	target, err := os.Create(path) // #nosec G304 -- test-controlled path
	if err != nil {
		t.Fatalf("create Devsy test binary: %v", err)
	}
	if _, err := io.Copy(target, source); err != nil {
		t.Fatalf("copy Devsy test binary: %v", err)
	}
	if err := target.Close(); err != nil {
		t.Fatalf("close Devsy test binary: %v", err)
	}
	childPIDFile := filepath.Join(dir, "child.pid")
	worker := exec.Command(path, "-test.run", "TestHelperProcess")
	worker.Env = helperEnv(helperEnvMarker+"=1", helperEnvPIDFile+"="+childPIDFile)
	if err := worker.Start(); err != nil {
		t.Fatalf("start legacy Devsy worker: %v", err)
	}
	t.Cleanup(func() {
		_ = worker.Process.Kill()
		_ = worker.Wait()
	})
	childPID := waitForPIDFile(t, childPIDFile)
	ref := ProcessRef{
		PID:      worker.Process.Pid,
		TreeKind: ProcessTreeLegacyPID,
		TreeID:   "devsy-up-abcdefghijkl",
	}
	if err := terminateLegacyRefWithoutIdentity(ref); err != nil {
		t.Fatalf("terminate legacy Devsy worker: %v", err)
	}
	assertNotRunningEventually(t, worker.Process.Pid)
	assertNotRunningEventually(t, childPID)
}

func TestCleanupExitedLegacyRefWithoutIdentityFailsClosed(t *testing.T) {
	err := cleanupExitedProcessRef(context.Background(), ProcessRef{
		PID: 4242, TreeKind: ProcessTreeLegacyPID,
	})
	if err == nil || !strings.Contains(err.Error(), "cannot verify descendants") {
		t.Fatalf("cleanupExitedProcessRef error = %v, want unverifiable descendants", err)
	}
}

func TestProcessRefRejectsInvalidPID(t *testing.T) {
	ref := ProcessRef{TreeKind: ProcessTreeLegacyPID}
	if err := terminateProcessRef(ref); err == nil {
		t.Fatal("terminateProcessRef accepted PID zero")
	}
	if err := cleanupExitedProcessRef(context.Background(), ref); err == nil {
		t.Fatal("cleanupExitedProcessRef accepted PID zero")
	}
}

func assertNotRunningEventually(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		running, err := isRunning(strconv.Itoa(pid))
		if err == nil && !running {
			return
		}
		time.Sleep(200 * time.Millisecond)
	}
	t.Fatalf("process %d still running after 15s", pid)
}

func TestIsRunningDetectsLiveAndExitedProcess(t *testing.T) {
	cmd := startHelper(t)
	assertRunning(t, cmd.Process.Pid)

	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_ = cmd.Wait()
	assertNotRunningEventually(t, cmd.Process.Pid)
}

func TestIsRunningRecognizesExitCode259AsExited(t *testing.T) {
	cmd := exec.Command(os.Args[0], "-test.run", "TestHelperProcess")
	cmd.Env = helperEnv(helperEnvMarker+"=1", helperEnvExitCode+"=259")
	if err := cmd.Start(); err != nil {
		t.Fatalf("start helper: %v", err)
	}
	processHandle, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		t.Fatalf("open helper process: %v", err)
	}
	defer func() { _ = windows.CloseHandle(processHandle) }()
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	result, err := windows.WaitForSingleObject(processHandle, 10_000)
	if err != nil {
		t.Fatalf("wait for helper: %v", err)
	}
	if result != windows.WAIT_OBJECT_0 {
		t.Fatalf("wait result = %#x, want WAIT_OBJECT_0", result)
	}

	running, err := isRunning(strconv.Itoa(cmd.Process.Pid))
	if err != nil {
		t.Fatalf("isRunning(%d): %v", cmd.Process.Pid, err)
	}
	if running {
		t.Fatal("isRunning returned true for exited process with exit code 259")
	}

	if err := cmd.Wait(); err == nil || cmd.ProcessState.ExitCode() != 259 {
		t.Fatalf("helper exit = %v (%v), want exit code 259", err, cmd.ProcessState)
	}
}

func TestStartSupervisedBackgroundAssignsWorkerToJobBeforeItRuns(t *testing.T) {
	dir := t.TempDir()
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	t.Setenv(config.EnvHome, dir)
	jobName := "devsy-test-suspended-worker"
	jobResult := filepath.Join(dir, "in-job")
	cmd := exec.Command(os.Args[0], "-test.run", "TestHelperProcess")
	cmd.Env = helperEnv(helperEnvMarker+"=1", helperEnvCheckJob+"="+jobResult)
	var ref ProcessRef
	if err := startSupervisedDetached(cmd, SupervisedStartOptions{
		Name: jobName,
		OnStarted: func(process ProcessRef) error {
			ref = process
			return nil
		},
	}, filepath.Join(dir, "streams")); err != nil {
		t.Fatalf("startSupervisedDetached: %v", err)
	}
	t.Cleanup(func() { _ = DefaultProcessController().Terminate(ref) })
	job, found, err := openWorkerJob(jobName)
	if err != nil || !found {
		t.Fatalf("open worker job after launcher exit: found=%t, err=%v", found, err)
	}
	_ = windows.CloseHandle(job)

	if result := waitForWorkerJobMembership(t, jobResult); result != "true" {
		t.Fatalf("worker job membership = %q, want true", result)
	}
}

func waitForWorkerJobMembership(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		data, err := os.ReadFile(path) // #nosec G304 -- test-controlled path
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("read job membership result: %v", err)
		}
		// WriteFile creates the file before it writes the result.
		if result := string(data); err == nil && (result == "true" || result == "false") {
			return result
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for job membership result: read %q, error %v", data, err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestKillTreeWithIdentityDoesNotFallbackToUnverifiedPID(t *testing.T) {
	worker := startHelper(t)
	jobName := "devsy-test-no-job-" + strconv.Itoa(worker.Process.Pid)
	identity, err := ProcessTreeIdentity(worker.Process.Pid)
	if err != nil {
		t.Fatalf("ProcessTreeIdentity: %v", err)
	}
	if identity == "" {
		t.Fatal("ProcessTreeIdentity returned empty identity for live worker")
	}
	if err := killTreeWithIdentity(
		strconv.Itoa(worker.Process.Pid),
		jobName,
		identity,
	); err == nil {
		t.Fatal("killTreeWithIdentity without a job object = nil for a live worker")
	}
	if running, err := isRunning(strconv.Itoa(worker.Process.Pid)); err != nil || !running {
		t.Fatalf("worker running=%t, err=%v", running, err)
	}
}

func TestKillTreeAfterWorkerExitWithoutIdentityFailsClosedWhenJobIsMissing(t *testing.T) {
	worker := startHelper(t)
	if err := worker.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_ = worker.Wait()

	err := killTreeAfterWorkerExit(strconv.Itoa(worker.Process.Pid), "devsy-up-abcdefghijkl", "")
	if err == nil ||
		!strings.Contains(err.Error(), "cannot verify descendants without process identity") {
		t.Fatalf("killTreeAfterWorkerExit error = %v, want fail-closed identity error", err)
	}
}

func TestOwnProcessTreeRejectsExistingJobObject(t *testing.T) {
	workerName := "devsy-test-existing-job-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	jobName, err := jobNameFor(workerName)
	if err != nil {
		t.Fatalf("resolve job name: %v", err)
	}
	name, err := windows.UTF16PtrFromString(jobName)
	if err != nil {
		t.Fatalf("convert job name: %v", err)
	}
	existingJob, err := windows.CreateJobObject(nil, name)
	if err != nil {
		t.Fatalf("create existing job object: %v", err)
	}
	defer func() { _ = windows.CloseHandle(existingJob) }()

	err = ownProcessTree(0, workerName)
	if err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("ownProcessTree with an existing job = %v, want already-exists error", err)
	}
}

func TestKillTreeWithIdentityFindsLegacyJobObject(t *testing.T) {
	worker := startHelper(t)
	workerName := "devsy-test-legacy-job-" + strconv.Itoa(worker.Process.Pid)
	name, err := windows.UTF16PtrFromString(workerName)
	if err != nil {
		t.Fatalf("convert legacy job name: %v", err)
	}
	job, err := windows.CreateJobObject(nil, name)
	if err != nil {
		t.Fatalf("create legacy job: %v", err)
	}
	defer func() { _ = windows.CloseHandle(job) }()

	process, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(worker.Process.Pid),
	)
	if err != nil {
		t.Fatalf("open helper process: %v", err)
	}
	defer func() { _ = windows.CloseHandle(process) }()
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		t.Fatalf("assign helper to legacy job: %v", err)
	}
	identity, err := ProcessTreeIdentity(worker.Process.Pid)
	if err != nil {
		t.Fatalf("ProcessTreeIdentity: %v", err)
	}
	if err := killTreeWithIdentity(
		strconv.Itoa(worker.Process.Pid),
		workerName,
		identity,
	); err != nil {
		t.Fatalf("killTreeWithIdentity: %v", err)
	}
	assertNotRunningEventually(t, worker.Process.Pid)
}

func TestKillTreeFindsLegacyJobObject(t *testing.T) {
	worker := startHelper(t)
	workerName := "devsy-test-legacy-cancel-" + strconv.Itoa(worker.Process.Pid)
	name, err := windows.UTF16PtrFromString(workerName)
	if err != nil {
		t.Fatalf("convert legacy job name: %v", err)
	}
	job, err := windows.CreateJobObject(nil, name)
	if err != nil {
		t.Fatalf("create legacy job: %v", err)
	}
	defer func() { _ = windows.CloseHandle(job) }()
	process, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(worker.Process.Pid),
	)
	if err != nil {
		t.Fatalf("open helper process: %v", err)
	}
	defer func() { _ = windows.CloseHandle(process) }()
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		t.Fatalf("assign helper to legacy job: %v", err)
	}

	if err := KillTree(strconv.Itoa(worker.Process.Pid), workerName); err != nil {
		t.Fatalf("KillTree: %v", err)
	}
	assertNotRunningEventually(t, worker.Process.Pid)
}

func TestKillTreeAfterWorkerExitFindsLegacyDetachedJob(t *testing.T) {
	worker := startHelper(t)
	workerName := "devsy-up-abcdefghijkl"
	name, err := windows.UTF16PtrFromString(workerName)
	if err != nil {
		t.Fatalf("convert legacy job name: %v", err)
	}
	job, err := windows.CreateJobObject(nil, name)
	if err != nil {
		t.Fatalf("create legacy job: %v", err)
	}
	defer func() { _ = windows.CloseHandle(job) }()

	process, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(worker.Process.Pid),
	)
	if err != nil {
		t.Fatalf("open helper process: %v", err)
	}
	defer func() { _ = windows.CloseHandle(process) }()
	if err := windows.AssignProcessToJobObject(job, process); err != nil {
		t.Fatalf("assign helper to legacy job: %v", err)
	}
	terminated, err := terminateJobAfterWorkerExit(workerName)
	if err != nil {
		t.Fatalf("terminateJobAfterWorkerExit: %v", err)
	}
	if !terminated {
		t.Fatal("terminateJobAfterWorkerExit found no legacy job")
	}
	assertNotRunningEventually(t, worker.Process.Pid)
}

func TestJobNameForSeparatesDevsyHomes(t *testing.T) {
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)

	t.Setenv(config.EnvHome, t.TempDir())
	first, err := jobNameFor("jupyter")
	if err != nil {
		t.Fatalf("jobNameFor first home: %v", err)
	}

	t.Setenv(config.EnvHome, t.TempDir())
	second, err := jobNameFor("jupyter")
	if err != nil {
		t.Fatalf("jobNameFor second home: %v", err)
	}
	if first == second {
		t.Fatalf("job names collide across Devsy homes: %q", first)
	}
}

func TestJobNameForCanonicalizesEquivalentHomePaths(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	first, err := jobNameFor("jupyter")
	if err != nil {
		t.Fatalf("jobNameFor first path: %v", err)
	}

	t.Setenv(config.EnvHome, strings.ToUpper(home))
	second, err := jobNameFor("jupyter")
	if err != nil {
		t.Fatalf("jobNameFor second path: %v", err)
	}
	if first != second {
		t.Fatalf("equivalent home paths have different job names: %q != %q", first, second)
	}
}

func TestJobNameForDoesNotRequireHomeDirectoryAtCancellation(t *testing.T) {
	home := filepath.Join(t.TempDir(), "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatalf("create home: %v", err)
	}
	t.Setenv(config.EnvHome, home)
	first, err := jobNameFor("jupyter")
	if err != nil {
		t.Fatalf("jobNameFor first call: %v", err)
	}
	if err := os.Remove(home); err != nil {
		t.Fatalf("remove home: %v", err)
	}
	second, err := jobNameFor("jupyter")
	if err != nil {
		t.Fatalf("jobNameFor second call: %v", err)
	}
	if first != second {
		t.Fatalf("missing home produced different job names: %q != %q", first, second)
	}
}

func TestTerminateJobForPIDFindsLegacyJobWhenScopedJobIsUnrelated(t *testing.T) {
	worker := startHelper(t)
	workerName := "devsy-test-legacy-fallback-" + strconv.Itoa(worker.Process.Pid)
	scopedName, err := jobNameFor(workerName)
	if err != nil {
		t.Fatalf("resolve scoped job name: %v", err)
	}
	scopedNamePtr, err := windows.UTF16PtrFromString(scopedName)
	if err != nil {
		t.Fatalf("convert scoped job name: %v", err)
	}
	scopedJob, err := windows.CreateJobObject(nil, scopedNamePtr)
	if err != nil {
		t.Fatalf("create scoped job: %v", err)
	}
	defer func() { _ = windows.CloseHandle(scopedJob) }()

	legacyNamePtr, err := windows.UTF16PtrFromString(workerName)
	if err != nil {
		t.Fatalf("convert legacy job name: %v", err)
	}
	legacyJob, err := windows.CreateJobObject(nil, legacyNamePtr)
	if err != nil {
		t.Fatalf("create legacy job: %v", err)
	}
	defer func() { _ = windows.CloseHandle(legacyJob) }()
	process, err := windows.OpenProcess(
		windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE,
		false,
		uint32(worker.Process.Pid),
	)
	if err != nil {
		t.Fatalf("open helper process: %v", err)
	}
	defer func() { _ = windows.CloseHandle(process) }()
	if err := windows.AssignProcessToJobObject(legacyJob, process); err != nil {
		t.Fatalf("assign helper to legacy job: %v", err)
	}

	terminated, err := terminateJobForPID(workerName, worker.Process.Pid)
	if err != nil {
		t.Fatalf("terminateJobForPID: %v", err)
	}
	if !terminated {
		t.Fatal("terminateJobForPID found no matching job")
	}
	assertNotRunningEventually(t, worker.Process.Pid)
}

func currentProcessInJob() (bool, error) {
	var inJob int32
	result, _, callErr := procIsProcessInJob.Call(
		uintptr(windows.CurrentProcess()),
		0,
		uintptr(unsafe.Pointer(&inJob)),
	)
	if result == 0 {
		return false, callErr
	}
	return inJob != 0, nil
}

func waitForPIDFile(t *testing.T, pidFile string) int {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(pidFile) // #nosec G304 -- test-controlled path
		if err == nil {
			pid, err := strconv.Atoi(strings.TrimSpace(string(data)))
			if err == nil && pid > 0 {
				return pid
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("no PID reported in %s", pidFile)
	return 0
}

func TestKillTerminatesProcessTree(t *testing.T) {
	pidFile := filepath.Join(t.TempDir(), "child.pid")
	parent := startHelper(t, helperEnvPIDFile+"="+pidFile)

	childPID := waitForPIDFile(t, pidFile)

	assertRunning(t, parent.Process.Pid)
	assertRunning(t, childPID)

	if err := Kill(strconv.Itoa(parent.Process.Pid)); err != nil {
		t.Fatalf("Kill(parent): %v", err)
	}

	assertNotRunningEventually(t, parent.Process.Pid)
	assertNotRunningEventually(t, childPID)
}

func TestKillOnAlreadyExitedProcessIsNoop(t *testing.T) {
	cmd := startHelper(t)
	if err := cmd.Process.Kill(); err != nil {
		t.Fatalf("kill helper: %v", err)
	}
	_ = cmd.Wait()
	assertNotRunningEventually(t, cmd.Process.Pid)

	if err := Kill(strconv.Itoa(cmd.Process.Pid)); err != nil {
		t.Errorf("Kill on exited process = %v, want nil", err)
	}
}

func TestKillIsIdempotent(t *testing.T) {
	cmd := startHelper(t)
	pid := strconv.Itoa(cmd.Process.Pid)

	if err := Kill(pid); err != nil {
		t.Fatalf("first Kill: %v", err)
	}
	if err := Kill(pid); err != nil {
		t.Errorf("second Kill = %v, want nil", err)
	}
}

func TestInvalidPIDReturnsError(t *testing.T) {
	for _, pid := range []string{"not-a-pid", "0", "-5"} {
		if _, err := isRunning(pid); err == nil {
			t.Errorf("isRunning(%q) = nil error, want rejection", pid)
		}
		if err := killTree(pid, ""); err == nil {
			t.Errorf("kill(%q) = nil, want error", pid)
		}
	}
}

func TestKillTerminatesOrphanedGrandchildViaJobObject(t *testing.T) {
	dir := t.TempDir()
	waitFile := filepath.Join(dir, "go")
	childPIDFile := filepath.Join(dir, "child.pid")
	grandchildPIDFile := filepath.Join(dir, "grandchild.pid")

	// The child spawns the grandchild and exits, orphaning the grandchild
	// from the perspective of parent-based termination.
	parentPIDFile := filepath.Join(dir, "parent.pid")
	parent := exec.Command(os.Args[0], "-test.run", "TestHelperProcess")
	parent.Env = helperEnv(
		helperEnvMarker+"=1",
		helperEnvWaitFile+"="+waitFile,
		helperEnvPIDFile+"="+childPIDFile,
		helperEnvChildPIDFile+"="+grandchildPIDFile,
		helperEnvExitAfterSpawn+"=1",
	)
	var ref ProcessRef
	if err := startSupervisedDetached(
		parent,
		SupervisedStartOptions{
			Name: "devsy-test-worker",
			OnStarted: func(process ProcessRef) error {
				ref = process
				return os.WriteFile(parentPIDFile, []byte(strconv.Itoa(process.PID)), 0o600)
			},
		},
		filepath.Join(dir, "streams"),
	); err != nil {
		t.Fatalf("startSupervisedDetached: %v", err)
	}
	parentPID := ref.PID
	identity, err := ProcessTreeIdentity(parentPID)
	if err != nil {
		t.Fatalf("ProcessTreeIdentity: %v", err)
	}
	if identity == "" {
		t.Fatalf("ProcessTreeIdentity(%d) returned an empty identity", parentPID)
	}
	t.Cleanup(
		func() { _ = KillTreeAfterWorkerExit(strconv.Itoa(parentPID), "devsy-test-worker", identity) },
	)
	if err := os.WriteFile(waitFile, []byte("go"), 0o600); err != nil {
		t.Fatalf("signal helper: %v", err)
	}

	childPID := waitForPIDFile(t, childPIDFile)
	grandchildPID := waitForPIDFile(t, grandchildPIDFile)
	assertNotRunningEventually(t, childPID)
	assertNotRunningEventually(t, parentPID)
	assertNotRunningEventually(t, grandchildPID)
	if err := killTreeAfterWorkerExit(
		strconv.Itoa(parentPID),
		"devsy-test-worker",
		identity,
	); err != nil {
		t.Fatalf("KillTreeAfterWorkerExit after natural tree cleanup: %v", err)
	}
}

func TestJobNameForMissingNestedHomeUsesCanonicalAncestor(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "parent")
	home := filepath.Join(parent, "home")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvHome, home)
	before, err := jobNameFor("jupyter")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(parent); err != nil {
		t.Fatal(err)
	}
	after, err := jobNameFor("jupyter")
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf("deleted nested home changed job identity: %q != %q", before, after)
	}
}

func TestJobNameForDeletedHomePreservesShortParentAlias(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "long parent directory for short alias")
	if err := os.Mkdir(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	parentPtr, err := windows.UTF16PtrFromString(parent)
	if err != nil {
		t.Fatal(err)
	}
	buffer := make([]uint16, 32768)
	length, err := windows.GetShortPathName(parentPtr, &buffer[0], uint32(len(buffer)))
	if err != nil {
		t.Fatal(err)
	}
	if length >= uint32(len(buffer)) {
		t.Fatal("short parent path exceeds buffer")
	}
	shortParent := windows.UTF16ToString(buffer[:length])
	if strings.EqualFold(parent, shortParent) {
		t.Skip("filesystem does not provide an 8.3 alias")
	}
	home := filepath.Join(shortParent, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv(config.EnvHome, home)
	before, err := jobNameFor("jupyter")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(home); err != nil {
		t.Fatal(err)
	}
	after, err := jobNameFor("jupyter")
	if err != nil {
		t.Fatal(err)
	}
	if before != after {
		t.Fatalf(
			"deleted home with short parent alias changed job identity: %q != %q",
			before,
			after,
		)
	}
}

func waitRef(cmd *exec.Cmd) ProcessRef {
	return ProcessRef{PID: cmd.Process.Pid, TreeKind: ProcessTreeWindowsJob}
}

func TestWaitForWorkerExitReturnsWhenWorkerExits(t *testing.T) {
	cmd := startHelper(t, helperEnvExitCode+"=0")
	start := time.Now()

	err := waitForWorkerExit(context.Background(), waitRef(cmd), time.Minute)
	if err != nil {
		t.Fatalf("waitForWorkerExit: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 30*time.Second {
		t.Fatalf("waitForWorkerExit took %v for a worker that exits at once", elapsed)
	}
	assertNotRunningEventually(t, cmd.Process.Pid)
}

func TestWaitForWorkerExitTimesOutWhileWorkerRuns(t *testing.T) {
	cmd := startHelper(t)
	timeout := 300 * time.Millisecond
	start := time.Now()

	err := waitForWorkerExit(context.Background(), waitRef(cmd), timeout)
	if err != nil {
		t.Fatalf("waitForWorkerExit: %v", err)
	}
	if elapsed := time.Since(start); elapsed < timeout {
		t.Fatalf("waitForWorkerExit returned after %v, before the %v timeout", elapsed, timeout)
	}
	assertRunning(t, cmd.Process.Pid)
}

func TestWaitForWorkerExitStopsWhenContextIsCancelled(t *testing.T) {
	cmd := startHelper(t)
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	err := waitForWorkerExit(cancelled, waitRef(cmd), time.Hour)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("waitForWorkerExit with cancelled context = %v, want context.Canceled", err)
	}

	ctx, stop := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer stop()
	start := time.Now()
	err = waitForWorkerExit(ctx, waitRef(cmd), time.Hour)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitForWorkerExit = %v, want context.DeadlineExceeded", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("waitForWorkerExit ignored the context for %v", elapsed)
	}
	assertRunning(t, cmd.Process.Pid)
}
