package devcontainer

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"reflect"
	"runtime"
	"testing"
	"time"

	"al.essio.dev/pkg/shellescape"
	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/agent/delivery"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/internal/version"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

const (
	stderrValue = "stderr"
	none        = "none"
)

const (
	testDockerHostEnvKey      = "DOCKER_HOST"
	testSetupSSHServerCommand = "ssh-server --stdio"
)

type setupSSHDriver struct {
	mockDriver
	command func(context.Context, *driver.CommandParams) error
}

func (d *setupSSHDriver) CommandDevContainer(
	ctx context.Context,
	params *driver.CommandParams,
) error {
	return d.command(ctx, params)
}

type writeCloser struct{ io.Writer }

func (writeCloser) Close() error { return nil }

func TestExecSetupSSHServer_SilentExecReturnsStartupSilence(t *testing.T) {
	stdin := bytes.NewBufferString("input")
	stdout := &bytes.Buffer{}
	stderr := &bytes.Buffer{}
	var got *driver.CommandParams
	d := &setupSSHDriver{command: func(ctx context.Context, params *driver.CommandParams) error {
		got = params
		<-ctx.Done()
		return ctx.Err()
	}}
	r := newTestRunner(d)

	err := r.execSetupSSHServer(
		context.Background(), agent.ExecRequest{
			Command: testSetupSSHServerCommand, Stdin: stdin, Stdout: stdout, Stderr: stderr,
		},
		agent.ExecStartupWatchdogOptions{Timeout: 50 * time.Millisecond},
	)
	var silenceErr *agent.ExecStartupSilenceError
	require.ErrorAs(t, err, &silenceErr)
	require.NotNil(t, got)
	assert.Equal(t, r.id, got.WorkspaceID)
	assert.Equal(t, "root", got.User)
	assert.Equal(t, testSetupSSHServerCommand, got.Command)
	assert.Same(t, stdin, got.Stdin)
	assert.NotNil(t, got.Stdout)
	assert.NotNil(t, got.Stderr)
	assert.True(t, got.RawStdout)
}

func TestExecSetupSSHServer_SilentExecClosesStdin(t *testing.T) {
	stdin, stdinPeer := net.Pipe()
	defer func() { _ = stdinPeer.Close() }()
	copyDone := make(chan struct{})
	d := &setupSSHDriver{command: func(ctx context.Context, params *driver.CommandParams) error {
		go func() {
			_, _ = io.Copy(io.Discard, params.Stdin)
			close(copyDone)
		}()
		<-ctx.Done()
		<-copyDone
		return ctx.Err()
	}}
	r := newTestRunner(d)

	err := r.execSetupSSHServer(
		context.Background(), agent.ExecRequest{Command: testSetupSSHServerCommand, Stdin: stdin},
		agent.ExecStartupWatchdogOptions{
			Timeout:                50 * time.Millisecond,
			TerminationWaitTimeout: time.Second,
		},
	)
	var silenceErr *agent.ExecStartupSilenceError
	require.ErrorAs(t, err, &silenceErr)
	select {
	case <-copyDone:
	default:
		t.Fatal("closing setup stdin did not unblock the command input copy")
	}
}

func TestExecSetupSSHServer_OutputDisarmsWatchdog(t *testing.T) {
	for _, stream := range []string{"stdout", stderrValue} {
		t.Run(stream, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			wrote := make(chan struct{})
			d := &setupSSHDriver{command: func(
				ctx context.Context,
				params *driver.CommandParams,
			) error {
				output := params.Stdout
				if stream == stderrValue {
					output = params.Stderr
				}
				_, _ = io.WriteString(output, "SSH activity")
				close(wrote)
				<-ctx.Done()
				return ctx.Err()
			}}
			r := newTestRunner(d)
			result := make(chan error, 1)
			go func() {
				result <- r.execSetupSSHServer(ctx, agent.ExecRequest{
					Command: testSetupSSHServerCommand, Stdout: io.Discard, Stderr: writeCloser{io.Discard},
				}, agent.ExecStartupWatchdogOptions{Timeout: 50 * time.Millisecond})
			}()
			<-wrote
			time.Sleep(100 * time.Millisecond)
			cancel()
			err := <-result
			assert.ErrorIs(t, err, context.Canceled)
			var silenceErr *agent.ExecStartupSilenceError
			assert.NotErrorAs(t, err, &silenceErr)
		})
	}
}

func TestNewAgentDelivery_RemoteDockerHostWiring(t *testing.T) {
	cases := []struct {
		name     string
		env      map[string]string
		wantType any
	}{
		{
			name:     "unset DOCKER_HOST uses local delivery",
			env:      nil,
			wantType: &delivery.LocalDockerDelivery{},
		},
		{
			name:     "unix socket DOCKER_HOST uses local delivery",
			env:      map[string]string{testDockerHostEnvKey: "unix:///var/run/docker.sock"},
			wantType: &delivery.LocalDockerDelivery{},
		},
		{
			name:     "ssh DOCKER_HOST uses remote delivery",
			env:      map[string]string{testDockerHostEnvKey: "ssh://user@localhost"},
			wantType: &delivery.RemoteDockerDelivery{},
		},
		{
			name:     "tcp DOCKER_HOST uses remote delivery",
			env:      map[string]string{testDockerHostEnvKey: "tcp://192.168.1.100:2376"},
			wantType: &delivery.RemoteDockerDelivery{},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := newTestRunner(&mockDriver{})
			r.workspaceConfig.Agent.Driver = provider2.DockerDriver
			r.workspaceConfig.Agent.Docker = provider2.ProviderDockerDriverConfig{Env: tc.env}

			got := r.newAgentDelivery()
			if reflect.TypeOf(got) != reflect.TypeOf(tc.wantType) {
				t.Errorf("newAgentDelivery() = %T, want %T", got, tc.wantType)
			}
		})
	}
}

func TestShouldChownWorkspace(t *testing.T) {
	cases := []struct {
		name             string
		goos             string
		isDockerDriver   bool
		isPodman         bool
		driverNeedsChown bool
		files            workspaceFiles
		want             bool
	}{
		{
			name: "linux docker host chowns files devsy placed there",
			goos: goosLinux, isDockerDriver: true, isPodman: false, want: true,
		},
		{
			name: "linux docker host keeps the owner of the user's own files",
			goos: goosLinux, isDockerDriver: true, files: userFiles, want: false,
		},
		{
			name: "non-docker driver always chowns (stream mounts)",
			goos: goosDarwin, isDockerDriver: false, isPodman: false, want: true,
		},
		{
			name: "docker desktop on macOS skips chown",
			goos: goosDarwin, isDockerDriver: true, isPodman: false, want: false,
		},
		{
			name: "docker desktop on windows skips chown",
			goos: goosWindows, isDockerDriver: true, isPodman: false, want: false,
		},
		{
			// Regression: previously skipped because podman uses the docker
			// driver, breaking non-root remoteUser on macOS/Windows.
			name: "podman on macOS chowns despite docker driver",
			goos: goosDarwin, isDockerDriver: true, isPodman: true, want: true,
		},
		{
			name: "podman on windows chowns despite docker driver",
			goos: goosWindows, isDockerDriver: true, isPodman: true, want: true,
		},
		{
			name: "podman on linux chowns files devsy placed there",
			goos: goosLinux, isDockerDriver: true, isPodman: true, want: true,
		},
		{
			name: "podman on linux keeps the owner of the user's own files",
			goos: goosLinux, isDockerDriver: true, isPodman: true, files: userFiles, want: false,
		},
		{
			// microsandbox shares the workspace over virtiofs root-owned, so a
			// non-root remote user needs the chown even on macOS.
			name:             "driver needing chown chowns despite docker driver on macOS",
			goos:             goosDarwin,
			isDockerDriver:   true,
			isPodman:         false,
			driverNeedsChown: true,
			want:             true,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := shouldChownWorkspace(
				c.goos, c.isPodman, !c.isDockerDriver || c.driverNeedsChown, c.files,
			)
			if got != c.want {
				t.Errorf("shouldChownWorkspace(%q, %v, %v) = %v, want %v",
					c.goos, c.isPodman, !c.isDockerDriver || c.driverNeedsChown, got, c.want)
			}
		})
	}
}

func TestRunnerIsPodmanRuntime(t *testing.T) {
	cases := []struct {
		name    string
		runtime string
		want    bool
	}{
		{name: "podman", runtime: string(docker.RuntimePodman), want: true},
		{name: "podman mixed case", runtime: "Podman", want: true},
		{name: "docker runtime", runtime: string(docker.RuntimeDocker), want: false},
		{name: "empty defaults to non-podman", runtime: "", want: false},
		{name: "nerdctl", runtime: string(docker.RuntimeNerdctl), want: false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &runner{
				workspaceConfig: &provider2.AgentWorkspaceInfo{
					Agent: provider2.ProviderAgentConfig{
						Docker: provider2.ProviderDockerDriverConfig{Runtime: c.runtime},
					},
				},
			}
			if got := r.isPodmanRuntime(); got != c.want {
				t.Errorf("isPodmanRuntime() with runtime=%q = %v, want %v", c.runtime, got, c.want)
			}
		})
	}
}

func TestResolvePullFromInsideContainer(t *testing.T) {
	cases := []struct {
		name string
		opts provider2.CLIOptions
		repo string
		want types.StrBool
	}{
		{
			name: "override true wins",
			opts: provider2.CLIOptions{PullFromInsideContainerOverride: new(true)},
			want: types.StrBool(stringTrue),
		},
		{
			name: "override false wins even with git source",
			opts: provider2.CLIOptions{PullFromInsideContainerOverride: new(false)},
			repo: "https://github.com/example/repo",
			want: types.StrBool(stringFalse),
		},
		{
			name: "no override, no git source -> empty",
			opts: provider2.CLIOptions{},
			want: "",
		},
		{
			name: "no override, no crane template -> empty even with git source",
			opts: provider2.CLIOptions{},
			repo: "https://github.com/example/repo",
			want: "",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got := resolvePullFromInsideContainer(c.opts, c.repo)
			if got != c.want {
				t.Errorf("got %q, want %q", got, c.want)
			}
		})
	}
}

const testLoginInteractiveShell = "loginInteractiveShell"

func TestBuildResult_DefaultUserEnvProbeOverride(t *testing.T) {
	r := &runner{
		workspaceConfig: &provider2.AgentWorkspaceInfo{
			CLIOptions: provider2.CLIOptions{
				DefaultUserEnvProbe: none,
			},
		},
	}

	mergedConfig := &config.MergedDevContainerConfig{}
	mergedConfig.UserEnvProbe = testLoginInteractiveShell

	params := &setupContainerParams{
		rawConfig:           &config.DevContainerConfig{},
		mergedConfig:        mergedConfig,
		substitutionContext: &config.SubstitutionContext{},
		containerDetails:    &config.ContainerDetails{},
	}

	result := r.buildResult(params)
	if result.MergedConfig.UserEnvProbe != none {
		t.Errorf("expected UserEnvProbe=%q, got %q", none, result.MergedConfig.UserEnvProbe)
	}
}

func TestBuildResult_DefaultUserEnvProbeEmpty(t *testing.T) {
	r := &runner{
		workspaceConfig: &provider2.AgentWorkspaceInfo{
			CLIOptions: provider2.CLIOptions{},
		},
	}

	mergedConfig := &config.MergedDevContainerConfig{}
	mergedConfig.UserEnvProbe = testLoginInteractiveShell

	params := &setupContainerParams{
		rawConfig:           &config.DevContainerConfig{},
		mergedConfig:        mergedConfig,
		substitutionContext: &config.SubstitutionContext{},
		containerDetails:    &config.ContainerDetails{},
	}

	result := r.buildResult(params)
	if result.MergedConfig.UserEnvProbe != testLoginInteractiveShell {
		t.Errorf(
			"expected UserEnvProbe=%q, got %q",
			testLoginInteractiveShell,
			result.MergedConfig.UserEnvProbe,
		)
	}
}

const testAgentInstallPath = "/home/vscode/.local/bin/devsy"

func TestAgentContainerPath(t *testing.T) {
	cases := []struct {
		name             string
		driverName       string
		agentInstallPath string
		want             string
	}{
		{
			name:       "non-kubernetes driver always uses the default",
			driverName: provider2.DockerDriver,
			want:       pkgconfig.ContainerDevsyHelperLocation,
		},
		{
			name:       "kubernetes driver with no override uses the default",
			driverName: provider2.KubernetesDriver,
			want:       pkgconfig.ContainerDevsyHelperLocation,
		},
		{
			name:             "kubernetes driver with AGENT_INSTALL_PATH uses the override",
			driverName:       provider2.KubernetesDriver,
			agentInstallPath: testAgentInstallPath,
			want:             testAgentInstallPath,
		},
		{
			name:             "non-kubernetes driver ignores a stray AgentInstallPath value",
			driverName:       provider2.DockerDriver,
			agentInstallPath: testAgentInstallPath,
			want:             pkgconfig.ContainerDevsyHelperLocation,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			r := &runner{
				workspaceConfig: &provider2.AgentWorkspaceInfo{
					Agent: provider2.ProviderAgentConfig{
						Driver: c.driverName,
						Kubernetes: provider2.ProviderKubernetesDriverConfig{
							AgentInstallPath: c.agentInstallPath,
						},
					},
				},
			}
			if got := r.agentContainerPath(); got != c.want {
				t.Errorf("agentContainerPath() = %q, want %q", got, c.want)
			}
		})
	}
}

type capturePostStartDelivery struct {
	delivery.AgentDelivery
	usesBinarySource bool
	called           bool
	opts             delivery.PostStartOptions
	err              error
}

func (d *capturePostStartDelivery) UsesBinarySource() bool { return d.usesBinarySource }

func (d *capturePostStartDelivery) DeliverPostStart(
	_ context.Context,
	opts delivery.PostStartOptions,
) error {
	d.called = true
	d.opts = opts
	return d.err
}

func TestShellPrefetchSkipsArchitectureLookup(t *testing.T) {
	for _, name := range []string{provider2.CustomDriver, provider2.AppleDriver} {
		t.Run(name, func(t *testing.T) {
			d := &architectureDriver{err: context.Canceled}
			r := newTestRunner(d)
			r.workspaceConfig.Agent.Driver = name
			require.IsType(t, &delivery.LegacyShellDelivery{}, r.newAgentDelivery())
			r.prefetchAgentBinary(context.Background())
			assert.Zero(t, d.architectureCalls)
		})
	}
}

func TestPostStartDeliverySkipsUnusedBinarySource(t *testing.T) {
	d := &architectureDriver{err: context.Canceled}
	r := newTestRunner(d)
	strategy := &capturePostStartDelivery{}
	require.NoError(t, r.deliverPostStart(context.Background(), strategy))
	assert.True(t, strategy.called)
	assert.Zero(t, d.architectureCalls)
	assert.Nil(t, strategy.opts.BinarySource)
	assert.Empty(t, strategy.opts.Arch)
	assert.Equal(t, r.id, strategy.opts.WorkspaceID)
	strategy.err = context.DeadlineExceeded
	assert.ErrorIs(t, r.deliverPostStart(context.Background(), strategy), strategy.err)
}

func TestPostStartDeliveryRetainsArchitectureForBinarySource(t *testing.T) {
	d := &architectureDriver{arch: arm64}
	r := newTestRunner(d)
	strategy := &capturePostStartDelivery{usesBinarySource: true}
	require.NoError(t, r.deliverPostStart(context.Background(), strategy))
	assert.True(t, strategy.called)
	assert.Equal(t, 1, d.architectureCalls)
	assert.Equal(t, arm64, strategy.opts.Arch)
	assert.NotNil(t, strategy.opts.BinarySource)
	strategy.called = false
	d.err = context.Canceled
	assert.ErrorIs(t, r.deliverPostStart(context.Background(), strategy), d.err)
	assert.False(t, strategy.called)
}

func TestPostStartDeliveryCustomAgentVersionPolicy(t *testing.T) {
	for _, tc := range []struct {
		name        string
		binaryPath  string
		envURL      string
		downloadURL string
		wantSkip    bool
	}{
		{name: "release agent"},
		{name: "empty local override", binaryPath: "  "},
		{name: "local override", binaryPath: "/custom/devsy", wantSkip: true},
		{name: "custom download", downloadURL: "http://localhost:8080/", wantSkip: true},
		{name: "environment download override", envURL: "http://localhost:8080", wantSkip: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(pkgconfig.EnvAgentBinary, tc.binaryPath)
			t.Setenv(pkgconfig.EnvAgentURL, tc.envURL)
			r := newTestRunner(&architectureDriver{arch: arm64})
			r.agentDownloadURL = tc.downloadURL
			strategy := &capturePostStartDelivery{usesBinarySource: true}
			require.NoError(t, r.deliverPostStart(context.Background(), strategy))
			wantSkip := tc.wantSkip || version.GetVersion() == version.DevVersion
			assert.Equal(t, wantSkip, strategy.opts.SkipVersionCheck)
		})
	}
}

func TestFallbackAgentDeliveryPreservesBothErrors(t *testing.T) {
	nativeErr := errors.New("exec-stream delivery stalled")
	legacyErr := errors.New("read ping: EOF")

	err := fallbackAgentDelivery(
		func() error { return nativeErr },
		func() error { return legacyErr },
	)
	require.Error(t, err)
	assert.ErrorIs(t, err, nativeErr)
	assert.ErrorIs(t, err, legacyErr)
	assert.Contains(t, err.Error(), "platform-native agent delivery failed")
	assert.Contains(t, err.Error(), "legacy agent injection failed")
}

func TestFallbackAgentDeliverySuccessfulPaths(t *testing.T) {
	for _, tc := range []struct {
		name       string
		nativeErr  error
		wantLegacy bool
	}{
		{name: "native success"},
		{name: "legacy recovery", nativeErr: errors.New("native failed"), wantLegacy: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			legacyCalled := false
			err := fallbackAgentDelivery(
				func() error { return tc.nativeErr },
				func() error { legacyCalled = true; return nil },
			)
			require.NoError(t, err)
			assert.Equal(t, tc.wantLegacy, legacyCalled)
		})
	}
}

type setupSSHArgvDriver struct {
	setupSSHDriver
	argv func(context.Context, string, []string, driver.Streams) error
}

func (d *setupSSHArgvDriver) CommandContainerArgv(
	ctx context.Context, workspaceID string, argv []string, streams driver.Streams,
) error {
	return d.argv(ctx, workspaceID, argv, streams)
}

func setupSSHArgvRunner(d driver.Driver) *runner {
	r := newTestRunner(d)
	r.workspaceConfig.Agent.Driver = provider2.KubernetesDriver
	r.workspaceConfig.Agent.Kubernetes.AgentInstallPath = "/agent dir/devsy';$(touch never)"
	r.workspaceConfig.Workspace = &provider2.Workspace{}
	r.workspaceConfig.Workspace.IDE.Name = string(pkgconfig.IDECodeServer)
	r.workspaceConfig.CLIOptions.SSHAuthSockID = "auth sock';$(touch never)"
	return r
}

func TestBuildSSHTunnelArgvPreservesLiteralArguments(t *testing.T) {
	setHostOptOut(t, "", "")
	for _, level := range []zapcore.Level{zapcore.InfoLevel, zapcore.DebugLevel} {
		log.InitTestObserved(t, level)
		r := setupSSHArgvRunner(&mockDriver{})
		want := []string{
			r.agentContainerPath(), "internal", "ssh-server", "--stdio",
			"--reuse-ssh-auth-sock", r.workspaceConfig.CLIOptions.SSHAuthSockID,
		}
		want = append(want, log.ForwardFlagArgs()...)
		assert.Equal(t, want, r.buildSSHTunnelArgv())
		r.workspaceConfig.Workspace.IDE.Name = none
		want = []string{r.agentContainerPath(), "internal", "ssh-server", "--stdio"}
		want = append(want, log.ForwardFlagArgs()...)
		assert.Equal(t, want, r.buildSSHTunnelArgv())
	}
}

func TestExecSetupSSHServerGeneratedArgv(t *testing.T) {
	var calls, shellCalls int
	var gotID string
	var gotArgv []string
	input := bytes.NewBufferString("stdin payload")
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	payload := []byte{0, 255, 's', 'e', 'c', 'r', 'e', 't', '\n'}
	d := &setupSSHArgvDriver{}
	d.command = func(context.Context, *driver.CommandParams) error {
		shellCalls++
		return errors.New("bootstrap shell is absent")
	}
	d.argv = func(_ context.Context, id string, argv []string, streams driver.Streams) error {
		calls++
		gotID, gotArgv = id, append([]string(nil), argv...)
		assert.Same(t, input, streams.Stdin)
		if _, err := streams.Stdout.Write(payload); err != nil {
			return err
		}
		_, err := streams.Stderr.Write(payload)
		return err
	}
	r := setupSSHArgvRunner(d)
	argv := r.buildSSHTunnelArgv()
	err := r.execSetupSSHServer(context.Background(), agent.ExecRequest{
		Command: shellescape.QuoteCommand(argv), Stdin: input, Stdout: stdout, Stderr: stderr,
	}, agent.ExecStartupWatchdogOptions{}, argv...)
	require.NoError(t, err)
	assert.Equal(t, 1, calls)
	assert.Zero(t, shellCalls)
	assert.Equal(t, r.id, gotID)
	assert.Equal(t, argv, gotArgv)
	assert.Equal(t, payload, stdout.Bytes())
	assert.Equal(t, payload, stderr.Bytes())
}

func TestExecSetupSSHServerArgvErrorDoesNotRetryShell(t *testing.T) {
	var argvCalls, shellCalls int
	wantErr := errors.New("agent exec failed")
	d := &setupSSHArgvDriver{}
	d.command = func(context.Context, *driver.CommandParams) error { shellCalls++; return nil }
	d.argv = func(context.Context, string, []string, driver.Streams) error {
		argvCalls++
		return wantErr
	}
	r := setupSSHArgvRunner(d)
	argv := r.buildSSHTunnelArgv()
	err := r.execSetupSSHServer(context.Background(), agent.ExecRequest{
		Command: shellescape.QuoteCommand(argv),
	}, agent.ExecStartupWatchdogOptions{}, argv...)
	assert.ErrorIs(t, err, wantErr)
	assert.Equal(t, 1, argvCalls)
	assert.Zero(t, shellCalls)
}

func TestExecSetupSSHServerGeneratedArgvFallsBackForUnsupportedDriver(t *testing.T) {
	var got *driver.CommandParams
	wantErr := errors.New("existing command result")
	d := &setupSSHDriver{command: func(_ context.Context, params *driver.CommandParams) error {
		got = params
		return wantErr
	}}
	r := setupSSHArgvRunner(d)
	argv := r.buildSSHTunnelArgv()
	command := shellescape.QuoteCommand(argv)
	err := r.execSetupSSHServer(context.Background(), agent.ExecRequest{
		Command: command,
	}, agent.ExecStartupWatchdogOptions{}, argv...)
	assert.ErrorIs(t, err, wantErr)
	require.NotNil(t, got)
	assert.Equal(t, command, got.Command)
	assert.Equal(t, r.id, got.WorkspaceID)
	assert.Equal(t, containerRootUser, got.User)
	assert.True(t, got.RawStdout)
}

func TestExecSetupSSHServerArgvStartupSilenceClosesOwnedInput(t *testing.T) {
	stdin, peer := net.Pipe()
	defer func() { _ = stdin.Close(); _ = peer.Close() }()
	done := make(chan struct{})
	d := &setupSSHArgvDriver{}
	d.command = func(context.Context, *driver.CommandParams) error {
		return errors.New("unexpected shell invocation")
	}
	d.argv = func(ctx context.Context, _ string, _ []string, streams driver.Streams) error {
		defer close(done)
		_, _ = io.Copy(io.Discard, streams.Stdin)
		return ctx.Err()
	}
	r := newTestRunner(d)
	err := r.execSetupSSHServer(context.Background(), agent.ExecRequest{Stdin: stdin},
		agent.ExecStartupWatchdogOptions{
			Timeout: 50 * time.Millisecond, TerminationWaitTimeout: time.Second,
		}, "agent", "internal", "ssh-server", "--stdio")
	var silenceErr *agent.ExecStartupSilenceError
	assert.ErrorAs(t, err, &silenceErr)
	select {
	case <-done:
	default:
		t.Error("startup silence returned without joining the blocked input copy")
	}
	// Failure cleanup closes the owned input before the bounded join too.
	_ = stdin.Close()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("argv command did not join after owned input closure")
	}
}

func TestExecSetupSSHServerArgvActivityRetainsCallerCancellation(t *testing.T) {
	for _, output := range []string{"stdout", stderrValue} {
		t.Run(output, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
			defer cancel()
			done := make(chan struct{})
			d := &setupSSHArgvDriver{}
			d.command = func(context.Context, *driver.CommandParams) error {
				return errors.New("unexpected shell invocation")
			}
			d.argv = func(ctx context.Context, _ string, _ []string, streams driver.Streams) error {
				defer close(done)
				writer := streams.Stdout
				if output == stderrValue {
					writer = streams.Stderr
				}
				if _, err := io.WriteString(writer, "ready"); err != nil {
					return err
				}
				<-ctx.Done()
				return ctx.Err()
			}
			r := newTestRunner(d)
			err := r.execSetupSSHServer(
				ctx,
				agent.ExecRequest{},
				agent.ExecStartupWatchdogOptions{
					Timeout: 50 * time.Millisecond,
				},
				"agent",
				"--stdio",
			)
			assert.ErrorIs(t, err, context.DeadlineExceeded)
			var silenceErr *agent.ExecStartupSilenceError
			assert.NotErrorAs(t, err, &silenceErr)
			select {
			case <-done:
			case <-time.After(time.Second):
				t.Fatal("argv command did not join caller cancellation")
			}
		})
	}
}

func TestBuildSetupCommandForwardsDotfilesTargetPath(t *testing.T) {
	r := setupSSHArgvRunner(&mockDriver{})
	r.workspaceConfig.CLIOptions.DotfilesTargetPath = "~/my dotfiles"
	command := r.buildSetupCommand("setup info", "workspace info", devsyFiles, nil)
	assert.Contains(t, command, "--dotfiles-target-path '~/my dotfiles'")
}

func TestBuildSetupCommandKeepsQuotedAgentPath(t *testing.T) {
	r := setupSSHArgvRunner(&mockDriver{})
	command := r.buildSetupCommand("setup info", "workspace info", devsyFiles, nil)
	assert.Contains(
		t,
		command,
		shellescape.Quote(r.agentContainerPath())+" internal agent container setup ",
	)
}

func TestExecSetupSSHServerWithoutGeneratedArgvKeepsShell(t *testing.T) {
	var argvCalls, shellCalls int
	command := "literal shell command; do not parse into argv"
	d := &setupSSHArgvDriver{}
	d.command = func(_ context.Context, params *driver.CommandParams) error {
		shellCalls++
		assert.Equal(t, command, params.Command)
		assert.Equal(t, containerRootUser, params.User)
		assert.True(t, params.RawStdout)
		return nil
	}
	d.argv = func(context.Context, string, []string, driver.Streams) error { argvCalls++; return nil }
	r := newTestRunner(d)
	require.NoError(t, r.execSetupSSHServer(context.Background(), agent.ExecRequest{
		Command: command,
	}, agent.ExecStartupWatchdogOptions{}))
	assert.Equal(t, 1, shellCalls)
	assert.Zero(t, argvCalls)
}

func TestMountedWorkspaceFiles(t *testing.T) {
	const local, folder = "/home/dev/project", "/workspaces/project"
	bind := func(destination string) config.ContainerMount {
		return config.ContainerMount{Type: mountTypeBind, Destination: destination}
	}
	cases := map[string]struct {
		content string
		mount   config.ContainerMount
		want    workspaceFiles
	}{
		"local folder bound in place": {local, bind(folder), userFiles},
		"parent of the folder bound":  {local, bind("/workspaces"), userFiles},
		"bind inside the folder":      {local, bind(folder + "/data"), userFiles},
		"unrelated bind":              {local, bind("/var/run/docker.sock"), devsyFiles},
		"sibling with a shared name":  {local, bind(folder + "-other"), devsyFiles},
		"named volume": {
			local,
			config.ContainerMount{Type: mountTypeVolume, Destination: folder},
			false,
		},
		"uploaded copy": {"/var/devsy/content", bind(folder), devsyFiles},
	}
	fakeHostUID(t, 1000)
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			r := &runner{workspaceConfig: &provider2.AgentWorkspaceInfo{
				ContentFolder: c.content,
				Workspace: &provider2.Workspace{
					Source: provider2.WorkspaceSource{LocalFolder: local},
				},
			}}

			got := r.mountedWorkspaceFiles(&setupContainerParams{
				containerDetails: &config.ContainerDetails{
					Mounts: []config.ContainerMount{c.mount},
				},
				substitutionContext: &config.SubstitutionContext{ContainerWorkspaceFolder: folder},
			})

			assert.Equal(t, c.want, got)
		})
	}
}

func fakeHostUID(t *testing.T, uid int) {
	t.Helper()
	previous := hostUID
	hostUID = func() int { return uid }
	t.Cleanup(func() { hostUID = previous })
}

func TestMountedWorkspaceFilesOnRootHost(t *testing.T) {
	const local, folder = "/home/dev/project", "/workspaces/project"
	fakeHostUID(t, 0)
	r := &runner{workspaceConfig: &provider2.AgentWorkspaceInfo{
		ContentFolder: local,
		Workspace: &provider2.Workspace{
			Source: provider2.WorkspaceSource{LocalFolder: local},
		},
	}}

	got := r.mountedWorkspaceFiles(&setupContainerParams{
		containerDetails: &config.ContainerDetails{
			Mounts: []config.ContainerMount{{Type: mountTypeBind, Destination: folder}},
		},
		substitutionContext: &config.SubstitutionContext{ContainerWorkspaceFolder: folder},
	})

	assert.Equal(t, devsyFiles, got)
}

func TestNestedVolumes(t *testing.T) {
	const folder, modules = "/workspaces/project", "/workspaces/project/node_modules"
	mount := func(kind, destination string) config.ContainerMount {
		return config.ContainerMount{Type: kind, Destination: destination}
	}

	got := nestedVolumes(&setupContainerParams{
		containerDetails: &config.ContainerDetails{Mounts: []config.ContainerMount{
			mount(mountTypeBind, folder),
			mount(mountTypeVolume, modules),
			mount(mountTypeVolume, "/var/lib/db"),
			mount(mountTypeBind, folder+"/shared"),
			mount("tmpfs", folder+"/tmp"),
		}},
		substitutionContext: &config.SubstitutionContext{ContainerWorkspaceFolder: folder},
	})

	assert.Equal(t, []string{modules}, got)
}

type hostOwnedDriver struct{ *mockDriver }

func (hostOwnedDriver) RequiresWorkspaceChown() bool { return false }

func TestSetupCommandChownsOnlyNestedVolumesOfUserFiles(t *testing.T) {
	if runtime.GOOS != goosLinux {
		t.Skip("volumes are only handed over on a Linux host")
	}
	r := &runner{
		workspaceConfig: &provider2.AgentWorkspaceInfo{},
		driver:          hostOwnedDriver{&mockDriver{}},
	}
	args := []string{}

	r.addChownFlag(&args, userFiles, []string{"/workspaces/my app/node_modules"})

	assert.NotContains(t, args, "--chown-workspace")
	assert.Equal(t, []string{"--chown-volume", "'/workspaces/my app/node_modules'"}, args)
}
