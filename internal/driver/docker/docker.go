package docker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/compose"
	"github.com/devsy-org/devsy/internal/docker"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

const (
	dockerExec = "exec"
	rootUser   = "root"
	osLinux    = "linux"
)

func makeEnvironment(env map[string]string) []string {
	if env == nil {
		return nil
	}

	ret := config.ObjectToList(env)
	if len(env) > 0 {
		log.Debugf(
			"using docker environment variables: names=%v",
			slices.Sorted(maps.Keys(env)),
		)
	}

	return ret
}

func NewDockerDriver(
	workspaceInfo *provider.AgentWorkspaceInfo,
) (driver.ImageDriver, error) {
	dockerCommand := "docker"
	if workspaceInfo.Agent.Docker.Path != "" {
		dockerCommand = workspaceInfo.Agent.Docker.Path
	}

	var builder docker.DockerBuilder
	var err error
	builder, err = docker.DockerBuilderFromString(workspaceInfo.Agent.Docker.Builder)
	if err != nil {
		return nil, err
	}

	var rt docker.ContainerRuntime
	if workspaceInfo.Agent.Docker.Runtime != "" {
		var err error
		rt, err = docker.RuntimeFromName(workspaceInfo.Agent.Docker.Runtime)
		if err != nil {
			return nil, fmt.Errorf("invalid runtime config: %w", err)
		}
	} else {
		rt = docker.DetectRuntime(dockerCommand)
	}

	elevator, err := docker.ElevatorFromName(workspaceInfo.Agent.Docker.Elevation)
	if err != nil {
		return nil, fmt.Errorf("invalid elevation config: %w", err)
	}

	log.Debugf("using docker command: command=%s, runtime=%s", dockerCommand, rt.Name())
	dockerHelper := &docker.DockerHelper{
		DockerCommand: dockerCommand,
		Environment:   makeEnvironment(workspaceInfo.Agent.Docker.Env),
		ContainerID:   workspaceInfo.Workspace.Source.Container,
		Builder:       builder,
		Runtime:       rt,
		Elevator:      elevator,
	}

	// Authenticate before any command runs, keeping the prompt out of the short
	// per-command probe timeouts that would otherwise kill it.
	if err := dockerHelper.EnsureElevated(); err != nil {
		return nil, err
	}

	scoped := workspaceInfo.Agent.Local == pkgconfig.BoolTrue &&
		len(workspaceInfo.CLIOptions.IDLabels) > 0
	return &dockerDriver{
		Docker:                     dockerHelper,
		IDLabels:                   workspaceInfo.CLIOptions.IDLabels,
		scopedLabels:               scoped,
		lifecycleContainerID:       workspaceInfo.LifecycleContainerID,
		lifecycleLabels:            workspaceInfo.ExecIDLabels,
		UpdateRemoteUserUIDDefault: workspaceInfo.CLIOptions.UpdateRemoteUserUIDDefault,
	}, nil
}

type dockerDriver struct {
	Docker                     *docker.DockerHelper
	Compose                    *compose.ComposeHelper
	IDLabels                   []string
	scopedLabels               bool
	lifecycleContainerID       string
	lifecycleLabels            []string
	UpdateRemoteUserUIDDefault string
}

// The docker driver supports the full image, compose, docker-helper, and
// snapshot-commit capabilities.
var (
	_ driver.MountDeliveryDriver  = (*dockerDriver)(nil)
	_ driver.RecreatePolicyDriver = (*dockerDriver)(nil)
	_ driver.WorkspaceChowner     = (*dockerDriver)(nil)

	_ driver.ImageDriver           = (*dockerDriver)(nil)
	_ driver.ComposeDriver         = (*dockerDriver)(nil)
	_ driver.DockerHelperProvider  = (*dockerDriver)(nil)
	_ driver.SnapshotCapableDriver = (*dockerDriver)(nil)
	_ driver.Preflighter           = (*dockerDriver)(nil)
	_ driver.ImageRunValidator     = (*dockerDriver)(nil)
)

// Preflight checks the runtime binary is installed and its daemon reachable,
// starting a stopped Podman machine unless auto-start is disabled.
func (d *dockerDriver) Preflight(ctx context.Context, opts driver.PreflightOptions) error {
	probe := dockerProbe{
		command:     d.Docker.DockerCommand,
		runtime:     d.Docker.GetRuntime().Name(),
		lookPath:    exec.LookPath,
		ping:        d.Docker.Ping,
		start:       d.Docker.StartPodmanMachine,
		diagnostics: d.Docker.RuntimeDiagnostics,
	}
	if podmanMachineApplicable {
		probe.machineExists = d.Docker.PodmanMachineExists
	} else {
		probe.rootless = isRootlessDockerHost(dockerHostValue(d.Docker.Environment))
		probe.startSocket = d.Docker.StartRootlessPodmanSocket
	}
	return runPreflight(ctx, opts, probe)
}

// dockerHostValue returns the DOCKER_HOST value from env (KEY=VALUE entries,
// as configured on DockerHelper.Environment), falling back to the process
// environment when env does not override it.
func dockerHostValue(env []string) string {
	for _, kv := range env {
		if rest, ok := strings.CutPrefix(kv, "DOCKER_HOST="); ok {
			return rest
		}
	}
	return os.Getenv("DOCKER_HOST")
}

// isRootlessDockerHost reports whether a DOCKER_HOST value targets a rootless
// Podman socket. A rootless socket lives under /run/user/<uid>/... (e.g.
// $XDG_RUNTIME_DIR/podman/podman.sock), while the rootful socket is at
// /run/podman/podman.sock.
func isRootlessDockerHost(host string) bool {
	if host == "" {
		return os.Geteuid() != 0
	}
	return strings.Contains(host, "/run/user/")
}

// dockerProbe bundles the operations runPreflight depends on so the branching
// can be exercised with fakes, without abstracting the whole DockerHelper.
type dockerProbe struct {
	// command is the runtime binary name (docker or podman) for lookPath and error messages.
	command string

	// runtime is the runtime name (docker or podman) for error messages.
	runtime docker.RuntimeName

	// lookPath is the operation that checks whether the runtime binary is installed.
	lookPath func(string) (string, error)

	// ping is the operation that checks whether the runtime daemon is reachable.
	ping func(context.Context) error

	// start is only set for the Podman case, where a machine may be stopped and needs
	// to be started. A nil value assumes a machine is running.
	start func(context.Context) error

	// machineExists is only set for the Podman case, where a machine may or may not exist.
	// A nil value assumes a machine exists.
	machineExists func(context.Context) (bool, error)

	// startSocket is only set for the rootless Linux case, where a Podman machine
	// does not exist and the user socket is often not running until first use.
	startSocket func(context.Context) error

	// rootless is true when Podman is running rootless (Linux non-root user).
	rootless bool

	// diagnostics resolves information about the effective docker runtime configuration.
	diagnostics func(context.Context) map[string]string
}

var podmanMachineApplicable = runtime.GOOS != osLinux

func runPreflight(ctx context.Context, opts driver.PreflightOptions, p dockerProbe) error {
	runtimeName := string(p.runtime)

	logRuntimeDiagnostics(ctx, p)

	if _, err := p.lookPath(p.command); err != nil {
		return &driver.PreflightError{
			Provider: runtimeName,
			Err:      fmt.Errorf("%s is not installed or not on PATH: %w", p.command, err),
		}
	}

	err := p.ping(ctx)
	if err == nil {
		return nil
	}

	if recoverPodman(ctx, opts, p) {
		return nil
	}

	if machineErr := checkPodmanMachine(ctx, p, err); machineErr != nil {
		return &driver.PreflightError{
			Provider: runtimeName,
			Err:      machineErr,
		}
	}

	reachability := formatReachabilityMessage(p.runtime, err)
	diagDetails := formatDiagnosticDetails(ctx, p)
	recommendation := formatDaemonRecommendation(p.runtime)

	return &driver.PreflightError{
		Provider: runtimeName,
		Err:      fmt.Errorf("%w: %s%s. %s", err, reachability, diagDetails, recommendation),
	}
}

func logRuntimeDiagnostics(ctx context.Context, p dockerProbe) {
	if p.diagnostics == nil || !log.DebugEnabled() {
		return
	}
	diag := p.diagnostics(ctx)
	log.Debugf(
		"docker runtime resolved: command=%s context=%s endpoint=%s docker_config=%s docker_host=%s docker_context=%s",
		diag["command"],
		diag["context"],
		diag["endpoint"],
		diag["docker_config"],
		diag["docker_host"],
		diag["docker_context"],
	)
}

func checkPodmanMachine(ctx context.Context, p dockerProbe, pingErr error) error {
	if p.runtime != docker.RuntimePodman || p.machineExists == nil {
		return nil
	}
	exists, checkErr := p.machineExists(ctx)
	if checkErr == nil && !exists {
		return fmt.Errorf("%w: podman machine is not running", pingErr)
	}
	return nil
}

func formatReachabilityMessage(runtime docker.RuntimeName, err error) string {
	if errors.Is(err, context.DeadlineExceeded) {
		return fmt.Sprintf(
			"%s daemon did not respond in time (it may just be slow to start, not necessarily down).",
			runtime,
		)
	}
	return fmt.Sprintf(
		"%s CLI is installed, but the selected %s daemon is unreachable.",
		runtime,
		runtime,
	)
}

func formatDiagnosticDetails(ctx context.Context, p dockerProbe) string {
	if p.diagnostics == nil {
		return ""
	}
	diag := p.diagnostics(ctx)
	socketInfo := ""
	if rest, ok := strings.CutPrefix(diag["endpoint"], "unix://"); ok {
		if _, statErr := os.Stat(rest); os.IsNotExist(statErr) {
			socketInfo = ", socket=not found"
		}
	}
	return fmt.Sprintf(
		" (context=%s, endpoint=%s, docker_config=%s, docker_host=%s, docker_context=%s%s)",
		diag["context"],
		diag["endpoint"],
		diag["docker_config"],
		diag["docker_host"],
		diag["docker_context"],
		socketInfo,
	)
}

func formatDaemonRecommendation(runtime docker.RuntimeName) string {
	if runtime == docker.RuntimePodman {
		return fmt.Sprintf("Check that the %s daemon is running.", runtime)
	}
	return fmt.Sprintf("Check that the %s daemon for the selected context is running.", runtime)
}

// recoverPodman attempts to bring a stopped Podman backend back up after a ping
// failure. Runtime is recovered if the ping is successful.
func recoverPodman(ctx context.Context, opts driver.PreflightOptions, p dockerProbe) bool {
	if p.runtime != docker.RuntimePodman || opts.DisableAutoStart {
		return false
	}

	if p.machineExists == nil { // nil assumes a machine exists, unless not applicable
		return recoverPodmanWithoutMachineList(ctx, p)
	}

	exists, err := p.machineExists(ctx)
	if err != nil {
		log.Warnf("failed to detect podman mode (machine list failed): %v", err)
		return false
	}
	if exists {
		return startPodmanMachine(ctx, p)
	}

	if !p.rootless { // rootful Podman without a machine is not recoverable
		log.Warnf("podman is not reachable and no machine exists, and this is not rootless")
		return false
	}

	return startPodmanSocket(ctx, p)
}

// recoverPodmanWithoutMachineList attempts to bring a stopped Podman backend back up after a
// ping failure, when podman machine is not applicable (Linux) or the machine list command is
// not available (rootless Linux). Runtime is recovered if the ping is successful.
func recoverPodmanWithoutMachineList(ctx context.Context, p dockerProbe) bool {
	if !podmanMachineApplicable {
		if !p.rootless {
			return false
		}
		return startPodmanSocket(ctx, p)
	}
	return startPodmanMachine(ctx, p)
}

func startPodmanMachine(ctx context.Context, p dockerProbe) bool {
	if p.start == nil {
		return false
	}
	log.Infof("podman machine is not running, attempting to start the machine.")
	if startErr := p.start(ctx); startErr != nil {
		log.Warnf("failed to start podman machine: %v", startErr)
		return false
	}

	return p.ping(ctx) == nil
}

func startPodmanSocket(ctx context.Context, p dockerProbe) bool {
	if p.startSocket == nil { // rootless Linux
		return false
	}

	log.Infof("podman is not reachable, attempting to start the rootless user socket.")
	if startErr := p.startSocket(ctx); startErr != nil {
		log.Warnf("failed to start rootless podman socket: %v", startErr)
		return false
	}

	return p.ping(ctx) == nil
}

func (d *dockerDriver) TargetArchitecture(ctx context.Context, workspaceId string) (string, error) {
	return runtime.GOARCH, nil
}

func (d *dockerDriver) ComposeHelper() (*compose.ComposeHelper, error) {
	if d.Compose != nil {
		return d.Compose, nil
	}

	var err error
	d.Compose, err = compose.NewComposeHelper(d.Docker)
	return d.Compose, err
}

func (d *dockerDriver) DockerHelper() (*docker.DockerHelper, error) {
	if d.Docker == nil {
		return nil, fmt.Errorf("no docker helper available")
	}

	return d.Docker, nil
}

func (d *dockerDriver) FindDevContainer(
	ctx context.Context,
	workspaceId string,
) (*config.ContainerDetails, error) {
	var containerDetails *config.ContainerDetails
	var err error
	if d.Docker.ContainerID != "" {
		containerDetails, err = d.findAttachment(ctx)
	} else if d.scopedLabels {
		containerDetails, err = d.findOwnedContainer(ctx, workspaceId)
	} else if d.lifecycleContainerID != "" {
		containerDetails, err = d.findLifecycleContainer(ctx)
	} else {
		containerDetails, err = d.Docker.FindDevContainer(
			ctx,
			config.GetIDLabels(workspaceId, d.IDLabels),
		)
	}
	if err != nil || containerDetails == nil {
		return containerDetails, err
	}

	ensureUserLabel(containerDetails)

	return containerDetails, nil
}

func ensureUserLabel(details *config.ContainerDetails) {
	if details == nil || details.Config.User == "" {
		return
	}
	if details.Config.Labels == nil {
		details.Config.Labels = make(map[string]string)
	}
	if details.Config.Labels[config.UserLabel] == "" {
		details.Config.Labels[config.UserLabel] = details.Config.User
	}
}

func (d *dockerDriver) RequiresMountStreaming() bool { return false }

func (d *dockerDriver) RecreateMode() driver.RecreateMode { return driver.RecreateDelete }

func (d *dockerDriver) RequiresWorkspaceChown() bool { return false }

func (d *dockerDriver) findAttachment(ctx context.Context) (*config.ContainerDetails, error) {
	details, err := d.Docker.FindContainerByID(ctx, []string{d.Docker.ContainerID})
	if err != nil || d.lifecycleContainerID == "" {
		return details, err
	}
	if details == nil || details.ID != d.lifecycleContainerID {
		return nil, errors.New(
			"attached container changed; restore its original name or attach under a new workspace ID",
		)
	}
	return details, nil
}

func (d *dockerDriver) findLifecycleContainer(
	ctx context.Context,
) (*config.ContainerDetails, error) {
	details, err := d.Docker.FindContainerByID(ctx, []string{d.lifecycleContainerID})
	if err != nil && !d.lifecycleContainerAbsent(ctx) {
		return nil, fmt.Errorf("inspect saved workspace container: %w", err)
	}
	if details != nil {
		if details.ID != d.lifecycleContainerID {
			return nil, errors.New("workspace container does not match the saved container ID")
		}
		if err := config.RequireContainerLabels(details, d.lifecycleLabels); err != nil {
			return nil, err
		}
	}
	return details, nil
}

func (d *dockerDriver) lifecycleContainerAbsent(ctx context.Context) bool {
	var ids strings.Builder
	args := []string{"ps", "-aq", "--no-trunc", "--filter", "id=" + d.lifecycleContainerID}
	err := d.Docker.Run(ctx, args, docker.Streams{Stdout: &ids})
	return err == nil && ids.Len() == 0
}

func (d *dockerDriver) StopsWithMainProcess() bool { return true }

func (d *dockerDriver) SupportsHostFileMounts() bool { return true }
