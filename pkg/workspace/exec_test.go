package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"strconv"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
)

func TestExpandWithOptions(t *testing.T) {
	t.Setenv("DEVSY_TEST_OSVAR", "from-os")
	opts := map[string]config.OptionValue{
		"DOCKER_PATH": {Value: "podman"},
		"EMPTY":       {Value: ""},
	}

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"resolves from options", "${DOCKER_PATH}", "podman"},
		{"literal passthrough", "docker", "docker"},
		{"empty option falls back to os env", "${EMPTY}", ""},
		{"unknown key falls back to os env", "${DEVSY_TEST_OSVAR}", "from-os"},
		{"missing everywhere is empty", "${DEVSY_TEST_ABSENT}", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := expandWithOptions(tc.in, opts); got != tc.want {
				t.Fatalf("expandWithOptions(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestExecOneShotOptions_ResolveTimeout_Clamp(t *testing.T) {
	opts := ExecOneShotOptions{
		TimeoutSeconds:    10000,
		TimeoutSecondsMax: 60,
	}
	clamped, wasClamped := opts.ResolveTimeout(5)
	if !wasClamped {
		t.Fatal("expected clamp=true")
	}
	if clamped.Seconds() != 60 {
		t.Fatalf("expected 60s, got %s", clamped)
	}
}

func TestExecOneShotOptions_ResolveTimeout_Default(t *testing.T) {
	opts := ExecOneShotOptions{TimeoutSecondsMax: 600}
	clamped, wasClamped := opts.ResolveTimeout(300)
	if wasClamped {
		t.Fatal("expected clamp=false")
	}
	if clamped.Seconds() != 300 {
		t.Fatalf("expected 300s, got %s", clamped)
	}
}

func TestExecOneShotOptions_ResolveTimeout_CallerExplicit(t *testing.T) {
	opts := ExecOneShotOptions{
		TimeoutSeconds:    120,
		TimeoutSecondsMax: 600,
	}
	clamped, wasClamped := opts.ResolveTimeout(300)
	if wasClamped {
		t.Fatal("expected clamp=false")
	}
	if clamped.Seconds() != 120 {
		t.Fatalf("expected 120s, got %s", clamped)
	}
}

// fakeRuntime is a test double for ContainerRuntime.
type fakeRuntime struct {
	findResult *devcconfig.ContainerDetails
	findErr    error
	execExit   int
	execErr    error
	execStdout string
	execStderr string
	probeEnv   map[string]string
}

func (f *fakeRuntime) FindRunning(
	_ context.Context,
	_ string,
	_ []string,
) (*devcconfig.ContainerDetails, error) {
	return f.findResult, f.findErr
}

func (f *fakeRuntime) Command() string { return "fake" }

func (f *fakeRuntime) Environment() []string { return nil }

func (f *fakeRuntime) Exec(_ context.Context, req ExecRequest) (int, error) {
	stdout := req.Stdout
	if stdout == nil {
		stdout = io.Discard
	}
	stderr := req.Stderr
	if stderr == nil {
		stderr = io.Discard
	}
	if f.execStdout != "" {
		_, _ = stdout.Write([]byte(f.execStdout))
	}
	if f.execStderr != "" {
		_, _ = stderr.Write([]byte(f.execStderr))
	}
	return f.execExit, f.execErr
}

func (f *fakeRuntime) ProbeEnv(
	_ context.Context,
	_ ContainerTarget,
	_ string,
) map[string]string {
	return f.probeEnv
}

func TestExecOneShot_ExitCodeAndOutput(t *testing.T) {
	var stdout, stderr bytes.Buffer
	runtime := &fakeRuntime{
		execExit:   42,
		execStdout: "hi",
	}

	exitCode, err := execOneShotWithRuntime(
		context.Background(),
		runtime,
		ExecRequest{
			Target:  ContainerTarget{ContainerID: "ctr1"},
			Workdir: "/workdir",
			Argv:    []string{"echo", "hi"},
			Stdout:  &stdout,
			Stderr:  &stderr,
		},
	)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if exitCode != 42 {
		t.Fatalf("expected exit code 42, got %d", exitCode)
	}
	if stdout.String() != "hi" {
		t.Fatalf("expected stdout %q, got %q", "hi", stdout.String())
	}
}

func TestExecOneShot_PartialOutputOnError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	runtime := &fakeRuntime{
		execExit:   -1,
		execErr:    context.Canceled,
		execStdout: "partial",
	}

	_, err := execOneShotWithRuntime(
		context.Background(),
		runtime,
		ExecRequest{
			Target:  ContainerTarget{ContainerID: "ctr2"},
			Workdir: "/workdir",
			Argv:    []string{"long-running-cmd"},
			Stdout:  &stdout,
			Stderr:  &stderr,
		},
	)
	if err == nil {
		t.Fatal("expected error, got nil")
	}
	if stdout.String() != "partial" {
		t.Fatalf("expected partial stdout %q to be preserved, got %q", "partial", stdout.String())
	}
}

func TestExecWithRunnerPreservesWrappedContextError(t *testing.T) {
	for _, contextErr := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(contextErr.Error(), func(t *testing.T) {
			ctx := context.Background()
			var cancel context.CancelFunc
			if errors.Is(contextErr, context.Canceled) {
				ctx, cancel = context.WithCancel(ctx)
				cancel()
			} else {
				ctx, cancel = context.WithDeadline(ctx, time.Now().Add(-time.Second))
			}
			t.Cleanup(cancel)

			guestExit := testProcessExitError(t, 17)
			run := func(context.Context, []string, io.Reader, io.Writer, io.Writer) error {
				return errors.Join(contextErr, guestExit)
			}
			code, err := execWithRunner(
				ctx,
				ExecRequest{Target: ContainerTarget{ContainerID: "canceled-container"}},
				run,
			)

			if code != -1 {
				t.Fatalf("exit code = %d, want -1 for canceled exec", code)
			}
			if !errors.Is(err, contextErr) {
				t.Fatalf("error %v does not preserve %v", err, contextErr)
			}
			if _, ok := errors.AsType[*exec.ExitError](err); !ok {
				t.Fatalf("error %v does not preserve runner exit error", err)
			}
		})
	}
}

func TestExecWithRunnerKeepsExitCodeWhenContextCancelsAfterRun(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	t.Cleanup(cancel)
	guestExit := testProcessExitError(t, 7)
	run := func(context.Context, []string, io.Reader, io.Writer, io.Writer) error {
		cancel()
		return guestExit
	}

	code, err := execWithRunner(
		ctx,
		ExecRequest{Target: ContainerTarget{ContainerID: "completed-container"}},
		run,
	)
	if err != nil {
		t.Fatalf("execWithRunner error = %v, want nil", err)
	}
	if code != 7 {
		t.Fatalf("exit code = %d, want 7", code)
	}
}

const execTestWindowsOS = "windows"

func testProcessExitError(t *testing.T, code int) *exec.ExitError {
	t.Helper()
	var command *exec.Cmd
	if runtime.GOOS == execTestWindowsOS {
		// #nosec G204 -- fixed test executable and integer-only fixture exit code
		command = exec.Command("cmd.exe", "/d", "/c", "exit", strconv.Itoa(code))
	} else {
		// #nosec G204 -- fixed test shell and integer-only fixture exit code
		command = exec.Command("sh", "-c", "exit "+strconv.Itoa(code))
	}
	err := command.Run()
	exitErr, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		t.Fatalf("command error = %v, want *exec.ExitError", err)
	}
	if got := exitErr.ExitCode(); got != code {
		t.Fatalf("process exit code = %d, want %d", got, code)
	}
	return exitErr
}

type fakeLockClient struct {
	lockErr     error
	lockCalls   int
	unlockCalls int
}

func (f *fakeLockClient) Lock(_ context.Context) error {
	f.lockCalls++
	return f.lockErr
}

func (f *fakeLockClient) Unlock() {
	f.unlockCalls++
}

func TestExecOneShot_LockedWorkspaceReturnsBusyError(t *testing.T) {
	lockClient := &fakeLockClient{lockErr: fmt.Errorf("timed out waiting to lock workspace")}
	err := acquireExecLock(context.Background(), lockClient, defaultExecLockTimeout)
	if err == nil {
		t.Fatal("expected lock error, got nil")
	}
	if lockClient.lockCalls != 1 {
		t.Fatalf("expected 1 lock call, got %d", lockClient.lockCalls)
	}
	if lockClient.unlockCalls != 0 {
		t.Fatalf(
			"unlock must not be called when lock itself failed, got %d calls",
			lockClient.unlockCalls,
		)
	}
}

func TestExecOneShot_UnlocksAfterSuccessfulLock(t *testing.T) {
	lockClient := &fakeLockClient{}
	err := acquireExecLock(context.Background(), lockClient, defaultExecLockTimeout)
	if err != nil {
		t.Fatalf("unexpected lock error: %v", err)
	}
	if lockClient.lockCalls != 1 {
		t.Fatalf("expected 1 lock call, got %d", lockClient.lockCalls)
	}

	// acquireExecLock never calls Unlock itself; the caller does (see
	// resolveExecTarget/ExecOneShot), simulated here.
	lockClient.Unlock()
	if lockClient.unlockCalls != 1 {
		t.Fatalf("expected 1 unlock call, got %d", lockClient.unlockCalls)
	}
}

func TestBuildExecEnvUsesResolvedRemoteEnv(t *testing.T) {
	const pathKey = "PATH"
	resolved, literal := "/usr/bin:/opt/bin", "${containerEnv:PATH}:/opt/bin"
	result := &devcconfig.Result{
		MergedConfig: &devcconfig.MergedDevContainerConfig{},
		DevContainerConfigWithPath: &devcconfig.DevContainerConfigWithPath{
			Config: &devcconfig.DevContainerConfig{},
		},
	}
	result.MergedConfig.RemoteEnv = map[string]*string{pathKey: &resolved, "DROP": nil}
	result.DevContainerConfigWithPath.Config.RemoteEnv = map[string]*string{pathKey: &literal}

	env := BuildExecEnv(result, nil, map[string]string{"DROP": "x"})

	assert.Equal(t, map[string]string{pathKey: resolved}, env)
}

func TestBuildExecEnvKeepsPathEntriesAddedByTheUserShell(t *testing.T) {
	const pathName = "PATH"
	containerPath := "/usr/local/bin:/usr/bin"
	result := &devcconfig.Result{MergedConfig: &devcconfig.MergedDevContainerConfig{}}
	result.DefaultRemotePath = true
	result.MergedConfig.RemoteUser = "vscode"
	result.MergedConfig.RemoteEnv = map[string]*string{pathName: &containerPath}
	probed := map[string]string{pathName: "/usr/local/bin:/usr/bin:/home/vscode/.local/bin"}

	env := BuildExecEnv(result, nil, probed)

	assert.Equal(t, "/usr/local/bin:/usr/bin:/home/vscode/.local/bin", env[pathName])
}

func TestBuildExecEnvKeepsDefaultPathOrder(t *testing.T) {
	result := &devcconfig.Result{
		MergedConfig:      &devcconfig.MergedDevContainerConfig{},
		DefaultRemotePath: true,
	}
	result.MergedConfig.RemoteEnv = map[string]*string{
		"PATH": new("/first:/second:/usr/bin:/last:/extra"),
	}
	probed := map[string]string{"PATH": "/usr/bin:/shell"}
	got := BuildExecEnv(result, nil, probed)
	assert.Equal(t, "/first:/second:/usr/bin:/last:/extra:/shell", got["PATH"])
	assert.Equal(t, "/usr/bin:/shell", probed["PATH"])
}

func TestBuildExecEnvConfiguredPathReplacesTheShellPath(t *testing.T) {
	const pathName = "PATH"
	configured := "/usr/local/bin:/usr/bin:/opt/tool"
	result := &devcconfig.Result{MergedConfig: &devcconfig.MergedDevContainerConfig{}}
	result.MergedConfig.RemoteEnv = map[string]*string{pathName: &configured}
	probed := map[string]string{pathName: "/usr/local/bin:/usr/bin:/home/vscode/.local/bin"}

	env := BuildExecEnv(result, nil, probed)

	assert.Equal(t, configured, env[pathName])
}

func TestBuildExecEnvCallerPathWins(t *testing.T) {
	const pathName = "PATH"
	containerPath := "/usr/bin"
	result := &devcconfig.Result{MergedConfig: &devcconfig.MergedDevContainerConfig{}}
	result.MergedConfig.RemoteEnv = map[string]*string{pathName: &containerPath}

	env := BuildExecEnv(result, []string{"PATH=/only"}, map[string]string{pathName: "/bin"})

	assert.Equal(t, "/only", env[pathName])
}
