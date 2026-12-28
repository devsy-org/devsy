package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/envfile"
	"github.com/devsy-org/devsy/internal/platform"
	client2 "github.com/devsy-org/devsy/pkg/client"
	"github.com/devsy-org/devsy/pkg/config"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
)

const (
	DefaultDockerCommand = "docker"
)

// defaultExecTimeoutSeconds bounds an exec when no caller or configured default
// applies. Long enough for typical build/test, short enough to surface hangs.
const defaultExecTimeoutSeconds = 300

type execLocker interface {
	Lock(ctx context.Context) error
	Unlock()
}

const defaultExecLockTimeout = 15 * time.Second

// acquireExecLock returns nil on success (caller must Unlock) or an error.
func acquireExecLock(ctx context.Context, client execLocker, timeout time.Duration) error {
	lockCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := client.Lock(lockCtx); err != nil {
		return fmt.Errorf("workspace busy (locked by a concurrent operation): %w", err)
	}
	return nil
}

type runtimeCommandSpec struct {
	defaultCmd string
	extract    func(*provider2.ProviderConfig) string
	onLoadErr  func(error)
}

func resolveRuntimeCommand(
	workspace *provider2.Workspace,
	override string,
	spec runtimeCommandSpec,
) string {
	if override != "" {
		return override
	}
	if workspace == nil || workspace.Context == "" {
		return spec.defaultCmd
	}

	providerConfig, err := provider2.LoadProviderConfig(
		workspace.Context,
		workspace.Provider.Name,
	)
	if err != nil {
		spec.onLoadErr(err)
		return spec.defaultCmd
	}

	if configured := spec.extract(providerConfig); configured != "" {
		if expanded := expandWithOptions(
			configured,
			workspace.Provider.Options,
		); expanded != "" {
			return expanded
		}
	}

	return spec.defaultCmd
}

// ResolveDockerCommand precedence: override -> provider config -> default.
func ResolveDockerCommand(
	workspace *provider2.Workspace,
	override string,
) string {
	return resolveRuntimeCommand(workspace, override, runtimeCommandSpec{
		defaultCmd: DefaultDockerCommand,
		extract: func(cfg *provider2.ProviderConfig) string {
			return cfg.Agent.Docker.Path
		},
		onLoadErr: func(err error) {
			log.Debugf("Failed to load provider config, defaulting to 'docker': %v", err)
		},
	})
}

func expandWithOptions(s string, options map[string]config.OptionValue) string {
	return os.Expand(s, func(key string) string {
		if opt, ok := options[key]; ok && opt.Value != "" {
			return opt.Value
		}
		return os.Getenv(key)
	})
}

func LoadExecResult(
	workspaceConfig *provider2.Workspace,
	containerDetails *devcconfig.ContainerDetails,
) *devcconfig.Result {
	if workspaceConfig == nil || workspaceConfig.Context == "" || workspaceConfig.ID == "" {
		return nil
	}

	result, err := provider2.LoadWorkspaceResult(workspaceConfig.Context, workspaceConfig.ID)
	if err != nil {
		log.Warnf("Error loading workspace result: %v", err)
		return nil
	}
	if result != nil {
		result.ContainerDetails = containerDetails
	}
	return result
}

func ResolveExecWorkdir(result *devcconfig.Result, workspaceName string) string {
	if folder := result.WorkspaceFolder(); folder != "" {
		return folder
	}
	return path.Join("/workspaces", workspaceName)
}

// BuildExecEnv merges probed env, result remote env, and caller-supplied env slices.
func BuildExecEnv(
	result *devcconfig.Result,
	cliEnv []string,
	probedEnv map[string]string,
) map[string]string {
	env := make(map[string]string, len(probedEnv))
	maps.Copy(env, probedEnv)

	if result != nil && result.MergedConfig != nil {
		remoteEnv := result.MergedConfig.RemoteEnv
		applyRemoteEnv(env, remoteEnv)
		if result.DefaultRemotePath {
			devcconfig.MergePATH(env, remoteEnv, probedEnv, devcconfig.GetRemoteUser(result))
		}
	}

	for _, e := range cliEnv {
		if k, v, ok := strings.Cut(e, "="); ok {
			env[k] = v
		}
	}

	return env
}

func applyRemoteEnv(env map[string]string, remoteEnv map[string]*string) {
	for k, v := range remoteEnv {
		if v == nil {
			delete(env, k)
		} else {
			env[k] = *v
		}
	}
}

func probeShellFlag(probe devcconfig.UserEnvProbe) string {
	switch probe {
	case devcconfig.LoginInteractiveShellProbe:
		return "-lic"
	case devcconfig.LoginShellProbe:
		return "-lc"
	case devcconfig.InteractiveShellProbe:
		return "-ic"
	default:
		return "-c"
	}
}

func userShellScript(shellFlag, command string) string {
	return `shell=$( (getent passwd "$(id -un)" || grep "^$(id -un):" /etc/passwd) | cut -d: -f7 )
case "$shell" in ""|*/nologin|*/false) shell=sh ;; esac
command -v "$shell" >/dev/null 2>&1 || shell=sh
exec "$shell" ` + shellFlag + ` '` + command + `'`
}

func buildProbeArgs(target ContainerTarget, script string) []string {
	args := []string{"exec"}
	if target.User != "" {
		args = append(args, "--user", target.User)
	}
	args = append(args, target.ContainerID, "sh", "-c", script)
	return args
}

func parseEnvOutput(out []byte, sep byte) map[string]string {
	entries := bytes.Split(out, []byte{sep})
	env := make(map[string]string, len(entries))
	for _, e := range entries {
		if len(e) == 0 {
			continue
		}
		name, value, ok := bytes.Cut(e, []byte{'='})
		if !ok || len(name) == 0 {
			continue
		}
		env[string(name)] = string(value)
	}
	delete(env, "PWD")
	return env
}

// ContainerRuntime abstracts find/exec/probe over a container runtime so
// callers and tests don't depend on a particular CLI (docker, podman, ...).
type ContainerRuntime interface {
	// FindRunning resolves a running container by workspace ID and/or labels.
	// A non-nil error includes the not-found and not-running cases.
	FindRunning(
		ctx context.Context,
		workspaceID string,
		idLabels []string,
	) (*devcconfig.ContainerDetails, error)

	// Exec runs req inside a container and returns the process exit code.
	// A non-nil error means the exec machinery itself failed (e.g. binary
	// missing), not a non-zero exit.
	Exec(ctx context.Context, req ExecRequest) (exitCode int, err error)

	// ProbeEnv reads the container's environment via shell. Returns an empty
	// map on any failure; probeMode comes from devcconfig.UserEnvProbe.
	ProbeEnv(ctx context.Context, target ContainerTarget, probeMode string) map[string]string
}

type CommandExitError = clierr.CommandExitError

// CommandRuntime exposes the native CLI used by legacy raw-command callers.
type CommandRuntime interface {
	ContainerRuntime

	// Command returns the container CLI binary to invoke for a raw
	// (interactive) exec that bypasses the helper.
	Command() string

	// Environment returns extra environment for the CLI process in raw execs.
	Environment() []string
}

// ExecRequest is the per-call input to ContainerRuntime.Exec.
type ExecRequest struct {
	Target     ContainerTarget
	Workdir    string
	Env        map[string]string
	Argv       []string
	Stdout     io.Writer
	Stderr     io.Writer
	Stdin      io.Reader
	TTY        bool
	LiveStdout bool
	LiveStderr bool
}

// ContainerTarget identifies a container and the user to exec as.
type ContainerTarget struct {
	ContainerID string
	User        string
}

// DockerRuntime is the production ContainerRuntime, shelling out to a
// docker-compatible binary.
type DockerRuntime struct {
	helper             *docker.DockerHelper
	localAgentDataPath *string
}

// NewDockerRuntime builds a DockerRuntime using ResolveDockerCommand to pick
// the binary; override wins if set.
func NewDockerRuntime(workspace *provider2.Workspace, override string) *DockerRuntime {
	return &DockerRuntime{
		helper: &docker.DockerHelper{
			DockerCommand: ResolveDockerCommand(workspace, override),
		},
	}
}

func (r *DockerRuntime) DockerCommand() string { return r.helper.DockerCommand }

// Command implements ContainerRuntime.
func (r *DockerRuntime) Command() string { return r.helper.DockerCommand }

// Environment implements ContainerRuntime.
func (r *DockerRuntime) Environment() []string { return r.helper.Environment }

func findRunningContainer(
	ctx context.Context,
	workspaceID string,
	idLabels []string,
	find func(context.Context, []string) (*devcconfig.ContainerDetails, error),
) (*devcconfig.ContainerDetails, error) {
	labels := devcconfig.GetIDLabels(workspaceID, idLabels)
	container, err := find(ctx, labels)
	if err != nil {
		return nil, fmt.Errorf("find container: %w", err)
	}
	return checkRunningContainer(workspaceID, container)
}

func checkRunningContainer(
	workspaceID string,
	container *devcconfig.ContainerDetails,
) (*devcconfig.ContainerDetails, error) {
	if container == nil {
		return nil, fmt.Errorf(
			"no running container found for workspace %q",
			workspaceID,
		)
	}

	if container.State.Status != devcconfig.ContainerStatusRunning {
		return nil, fmt.Errorf(
			"container %s is not running (status: %s)",
			container.ID,
			container.State.Status,
		)
	}

	return container, nil
}

func (r *DockerRuntime) FindRunning(
	ctx context.Context,
	workspaceID string,
	idLabels []string,
) (*devcconfig.ContainerDetails, error) {
	return findRunningContainer(ctx, workspaceID, idLabels, r.helper.FindDevContainer)
}

func (r *DockerRuntime) Exec(ctx context.Context, req ExecRequest) (int, error) {
	run := r.runner()
	if req.LiveStdout || req.LiveStderr {
		run = r.liveRunner(req.LiveStdout, req.LiveStderr, req.Env)
	}
	return execWithRunner(ctx, req, r.privateEnvRunner(len(req.Argv), run))
}

func (r *DockerRuntime) ProbeEnv(
	ctx context.Context,
	target ContainerTarget,
	probe string,
) map[string]string {
	return probeEnvWithRunner(ctx, target, probe, r.runner())
}

func (r *DockerRuntime) privateEnvRunner(argvLen int, run containerRunFunc) containerRunFunc {
	return func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
		split := len(args) - argvLen - 1
		flags, cleanup := r.helper.PrivateEnvArgs(args[:split:split])
		defer cleanup()
		return run(ctx, append(flags, args[split:]...), stdin, stdout, stderr)
	}
}

func (r *DockerRuntime) liveRunner(
	liveStdout, liveStderr bool,
	env map[string]string,
) containerRunFunc {
	redactionEnv := make([]string, 0, len(env))
	for key, value := range env {
		redactionEnv = append(redactionEnv, key+"="+value)
	}
	return func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
		streams := docker.Streams{
			Stdin:        stdin,
			Stdout:       stdout,
			Stderr:       stderr,
			RedactionEnv: redactionEnv,
		}
		if liveStdout {
			streams.Stdout, streams.LiveStdout = nil, stdout
		}
		if liveStderr {
			streams.Stderr, streams.LiveStderr = nil, stderr
		}
		return r.helper.Run(ctx, args, streams)
	}
}

// runner adapts the helper's Streams-based Run to containerRunFunc.
func (r *DockerRuntime) runner() containerRunFunc {
	return func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
		return r.helper.Run(ctx, args, docker.Streams{Stdin: stdin, Stdout: stdout, Stderr: stderr})
	}
}

// containerRunFunc executes a container CLI invocation. Both DockerHelper.Run
// and AppleHelper.Run satisfy this signature, letting the exec and env-probe
// logic be shared across runtimes.
type containerRunFunc func(
	ctx context.Context,
	args []string,
	stdin io.Reader,
	stdout, stderr io.Writer,
) error

// execWithRunner builds the exec argument list and runs it via run, translating
// a non-zero process exit into a returned exit code rather than an error.
// execFlags returns the docker exec options that precede the container ID.
func execFlags(req ExecRequest) []string {
	args := []string{"exec", "-i"}
	if req.TTY {
		args = append(args, "-t")
	}
	for k, v := range req.Env {
		args = append(args, "-e", k+"="+v)
	}
	if req.Workdir != "" {
		args = append(args, "--workdir", req.Workdir)
	}
	if req.Target.User != "" {
		args = append(args, "--user", req.Target.User)
	}

	return args
}

func discardIfNil(w io.Writer) io.Writer {
	if w == nil {
		return io.Discard
	}

	return w
}

func execWithRunner(ctx context.Context, req ExecRequest, run containerRunFunc) (int, error) {
	execArgs := execFlags(req)
	execArgs = append(execArgs, req.Target.ContainerID)
	execArgs = append(execArgs, req.Argv...)

	err := run(ctx, execArgs, req.Stdin, discardIfNil(req.Stdout), discardIfNil(req.Stderr))
	if err == nil {
		return 0, nil
	}
	if ctxErr := ctx.Err(); ctxErr != nil && errors.Is(err, ctxErr) {
		return -1, fmt.Errorf("exec in container %s: %w", req.Target.ContainerID, err)
	}
	if exitErr, ok := errors.AsType[*exec.ExitError](err); ok {
		if outputErr, found := errors.AsType[*docker.LiveOutputError](err); found {
			return exitErr.ExitCode(), outputErr
		}
		return exitErr.ExitCode(), nil
	}
	if outputErr, found := err.(*docker.LiveOutputError); found {
		return 0, outputErr
	}
	return -1, fmt.Errorf("exec in container %s: %w", req.Target.ContainerID, err)
}

// probeEnvWithRunner reads the container environment via a shell, tolerating
// failure by returning an empty map.
func probeEnvWithRunner(
	ctx context.Context,
	target ContainerTarget,
	probe string,
	run containerRunFunc,
) map[string]string {
	env := probeEnvWithCommand(ctx, probe, func(script string, stdout io.Writer) error {
		return run(ctx, buildProbeArgs(target, script), nil, stdout, io.Discard)
	})
	applyContainerEnvFile(ctx, target, env, run)
	return env
}

func applyContainerEnvFile(
	ctx context.Context,
	target ContainerTarget,
	env map[string]string,
	run containerRunFunc,
) {
	args := execFlags(ExecRequest{Target: target})
	args = append(args, target.ContainerID, "cat", envfile.Location())
	var stdout bytes.Buffer
	if err := run(ctx, args, nil, &stdout, io.Discard); err != nil {
		log.Debugf("no workspace environment file in the container: %v", err)
		return
	}
	values, err := envfile.Parse(stdout.Bytes())
	if err != nil {
		log.Debugf("ignoring unreadable workspace environment file: %v", err)
		return
	}
	for name, value := range values {
		if _, probed := env[name]; name == "PATH" && probed {
			continue
		}
		env[name] = value
	}
}

type probeCommand func(script string, stdout io.Writer) error

func probeEnvWithCommand(ctx context.Context, probe string, run probeCommand) map[string]string {
	userEnvProbe, err := devcconfig.NewUserEnvProbe(probe)
	if err != nil {
		log.Warnf("Invalid userEnvProbe %q, using default: %v", probe, err)
		userEnvProbe = devcconfig.DefaultUserEnvProbe
	}
	if userEnvProbe == devcconfig.NoneProbe {
		return map[string]string{}
	}
	shellFlag := probeShellFlag(userEnvProbe)
	var stdout bytes.Buffer
	sep := byte(0)
	if err := run(userShellScript(shellFlag, "cat /proc/self/environ"), &stdout); err != nil {
		if ctx.Err() != nil {
			return map[string]string{}
		}
		stdout.Reset()
		if err := run(userShellScript(shellFlag, "printenv"), &stdout); err != nil {
			log.Warnf("Failed to probe user env: %v", err)
			return map[string]string{}
		}
		sep = '\n'
	}
	return parseEnvOutput(stdout.Bytes(), sep)
}

// ExecOneShotOptions configures a single non-interactive exec inside a
// workspace's running container.
type ExecOneShotOptions struct {
	WorkspaceName         string
	LocalOnly             bool
	Command               []string
	Workdir               string
	Env                   map[string]string
	IDLabels              []string // extra labels that narrow the lookup within the workspace
	TimeoutSeconds        int
	TimeoutSecondsDefault int
	TimeoutSecondsMax     int
	Owner                 platform.OwnerFilter
	Context               string
	Provider              string
	Stdin                 io.Reader
	Stdout                io.Writer
	Stderr                io.Writer
}

// ExecOneShotResult is the outcome of an ExecOneShot call.
type ExecOneShotResult struct {
	ExitCode       int
	DurationMS     int64
	TimedOut       bool
	TimeoutSeconds int
	Clamped        bool
}

// ResolveTimeout picks the first positive of TimeoutSeconds,
// TimeoutSecondsDefault, fallbackDefault, then clamps by TimeoutSecondsMax.
// The bool is true when clamping applied.
func (o ExecOneShotOptions) ResolveTimeout(fallbackDefault int) (time.Duration, bool) {
	want := o.TimeoutSeconds
	if want <= 0 {
		want = o.TimeoutSecondsDefault
	}
	if want <= 0 {
		want = fallbackDefault
	}
	if o.TimeoutSecondsMax > 0 && want > o.TimeoutSecondsMax {
		return time.Duration(o.TimeoutSecondsMax) * time.Second, true
	}
	return time.Duration(want) * time.Second, false
}

// ExecOneShot runs opts.Command in the workspace's container, capturing
// stdout/stderr via the provided writers. Never reads stdin, never allocates a TTY.
func ExecOneShot(ctx context.Context, opts ExecOneShotOptions) (*ExecOneShotResult, error) {
	if opts.WorkspaceName == "" {
		return nil, fmt.Errorf("workspace name is required")
	}
	if len(opts.Command) == 0 {
		return nil, fmt.Errorf("command is required")
	}

	timeout, clamped := opts.ResolveTimeout(defaultExecTimeoutSeconds)

	// Resolve under the parent context so docker lookup doesn't eat the exec budget.
	resolved, err := resolveExecTarget(ctx, opts)
	if err != nil {
		return nil, err
	}
	defer resolved.unlock()

	execCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	start := time.Now()
	exitCode, runErr := execOneShotWithRuntime(execCtx, resolved.runtime, ExecRequest{
		Target:  resolved.target,
		Workdir: resolved.workdir,
		Env:     resolved.envMap,
		Argv:    opts.Command,
		Stdin:   opts.Stdin,
		Stdout:  opts.Stdout,
		Stderr:  opts.Stderr,
	})
	duration := time.Since(start)

	res := &ExecOneShotResult{
		ExitCode:       exitCode,
		DurationMS:     duration.Milliseconds(),
		Clamped:        clamped,
		TimeoutSeconds: int(timeout.Seconds()),
	}
	if parentErr := ctx.Err(); parentErr != nil {
		res.ExitCode = -1
		return res, parentErr
	}
	if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = -1
		return res, nil
	}
	if runErr != nil {
		return res, runErr
	}
	return res, nil
}

// execOneShotWithRuntime is the testable seam: takes an already-resolved
// runtime so fakes can be injected without touching workspace lookup.
func execOneShotWithRuntime(
	ctx context.Context,
	runtime ContainerRuntime,
	req ExecRequest,
) (int, error) {
	return runtime.Exec(ctx, req)
}

// findWorkspaceContainer uses the runner ID when no custom identity is known.
func findWorkspaceContainer(
	ctx context.Context,
	runtime ContainerRuntime,
	workspaceConfig *provider2.Workspace,
	extraLabels []string,
) (*devcconfig.ContainerDetails, error) {
	runnerID := devcontainer.GetRunnerIDFromWorkspace(workspaceConfig)
	if _, ok := runtime.(*tunnelRuntime); ok {
		// The tunnel matches the workspace by ID, and not every driver records
		// the runner label on its containers.
		return runtime.FindRunning(ctx, runnerID, extraLabels)
	}
	labels := append(devcconfig.GetDockerLabelForID(runnerID), extraLabels...)
	return runtime.FindRunning(ctx, runnerID, labels)
}

type resolvedExecTarget struct {
	runtime ContainerRuntime
	target  ContainerTarget
	workdir string
	envMap  map[string]string
	unlock  func()
}

func resolveExecTarget(ctx context.Context, opts ExecOneShotOptions) (resolvedExecTarget, error) {
	devsyConfig, err := config.LoadConfig(opts.Context, opts.Provider)
	if err != nil {
		return resolvedExecTarget{}, fmt.Errorf("load config: %w", err)
	}

	client, err := openExecWorkspace(ctx, devsyConfig, opts)
	if err != nil {
		return resolvedExecTarget{}, fmt.Errorf("resolve workspace: %w", err)
	}

	if err := acquireExecLock(ctx, client, defaultExecLockTimeout); err != nil {
		return resolvedExecTarget{}, err
	}
	unlock := client.Unlock

	workspaceConfig := client.WorkspaceConfig()
	runtime, err := NewWorkspaceRuntime(devsyConfig, client, "")
	if err != nil {
		unlock()
		return resolvedExecTarget{}, err
	}
	if local, ok := runtime.(*DockerRuntime); ok && opts.LocalOnly {
		local.helper.Elevator = local.helper.Elevator.NonInteractive()
	}

	containerDetails, execResult, err := resolveExecContainer(
		ctx, runtime, workspaceConfig, opts.IDLabels,
	)
	if err != nil {
		unlock()
		return resolvedExecTarget{}, err
	}

	target, workdir, envMap := buildExecTargetEnv(ctx, buildExecTargetEnvParams{
		runtime:       runtime,
		opts:          opts,
		execResult:    execResult,
		containerID:   containerDetails.ID,
		workspaceName: client.Workspace(),
	})

	return resolvedExecTarget{
		runtime: runtime,
		target:  target,
		workdir: workdir,
		envMap:  envMap,
		unlock:  unlock,
	}, nil
}

func openExecWorkspace(
	ctx context.Context, cfg *config.Config, opts ExecOneShotOptions,
) (client2.BaseWorkspaceClient, error) {
	if opts.LocalOnly {
		return OpenLocal(cfg, opts.WorkspaceName)
	}
	return Get(ctx, GetOptions{
		DevsyConfig: cfg,
		Args:        []string{opts.WorkspaceName},
		Owner:       opts.Owner,
	})
}

type buildExecTargetEnvParams struct {
	runtime       ContainerRuntime
	opts          ExecOneShotOptions
	execResult    *devcconfig.Result
	containerID   string
	workspaceName string
}

func buildExecTargetEnv(
	ctx context.Context,
	params buildExecTargetEnvParams,
) (ContainerTarget, string, map[string]string) {
	execResult := params.execResult
	workdir := params.opts.Workdir
	if workdir == "" {
		workdir = ResolveExecWorkdir(execResult, params.workspaceName)
	}

	user := ""
	if execResult != nil {
		user = devcconfig.GetRemoteUser(execResult)
	}

	target := ContainerTarget{
		ContainerID: params.containerID,
		User:        user,
	}

	userEnvProbe := ""
	if execResult != nil && execResult.MergedConfig != nil {
		userEnvProbe = execResult.MergedConfig.UserEnvProbe
	}
	probedEnv := params.runtime.ProbeEnv(ctx, target, userEnvProbe)
	envMap := BuildExecEnv(execResult, envMapToSlice(params.opts.Env), probedEnv)

	return target, workdir, envMap
}

func envMapToSlice(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}
