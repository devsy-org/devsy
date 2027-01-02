package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/driver/runargs"
	"github.com/devsy-org/devsy/internal/netlimit"
	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/devsy-org/devsy/internal/subprocess"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
)

const (
	containerRestartAttempts = 3

	// snapshotImageLabel marks a committed image as a devsy workspace snapshot,
	// so it's identifiable via `docker inspect`/`docker images --filter`.
	snapshotImageLabel = "sh.devsy.snapshot=true"
)

var errContainerNotFound = errors.New("container not found")

func (d *dockerDriver) requireDevContainer(
	ctx context.Context,
	workspaceID string,
) (*config.ContainerDetails, error) {
	container, err := d.FindDevContainer(ctx, workspaceID)
	if err != nil {
		return nil, err
	} else if container == nil {
		return nil, errContainerNotFound
	}
	return container, nil
}

func (d *dockerDriver) CommandDevContainer(
	ctx context.Context,
	params *driver.CommandParams,
) (err error) {
	defer func() { err = withContextErr(ctx, err) }()

	container, err := d.requireDevContainer(ctx, params.WorkspaceID)
	if params.RequireRunning && errors.Is(err, errContainerNotFound) {
		return fmt.Errorf("%w: %w", driver.ErrNotRunning, err)
	}
	if err != nil {
		return err
	}

	if params.RequireRunning {
		if container.State.Status != config.ContainerStatusRunning {
			return fmt.Errorf("%w: container is %q", driver.ErrNotRunning, container.State.Status)
		}
	} else if err := d.ensureContainerRunning(ctx, container); err != nil {
		return err
	}

	args := []string{dockerExec}
	if params.Stdin != nil {
		args = append(args, "-i")
	}
	args = append(args, "-u", params.User, container.ID, "sh", "-c", params.Command)
	err = d.Docker.Run(ctx, args, docker.Streams{
		Stdin:  params.Stdin,
		Stdout: params.Stdout,
		Stderr: params.Stderr,
	})
	if err != nil {
		return fmt.Errorf("run command in container: %w", err)
	}
	return nil
}

func withContextErr(ctx context.Context, err error) error {
	cause := ctx.Err()
	if err == nil || cause == nil || errors.Is(err, cause) {
		return err
	}
	return fmt.Errorf("%w: %w", cause, err)
}

// SupportsRequireRunning reports that CommandDevContainer honors RequireRunning.
func (d *dockerDriver) SupportsRequireRunning() bool { return true }

// ensureContainerRunning checks the container's state and starts it if necessary.
func (d *dockerDriver) ensureContainerRunning(
	ctx context.Context,
	container *config.ContainerDetails,
) error {
	status := container.State.Status
	if status == config.ContainerStatusRunning {
		return nil
	}
	limited, err := d.hasLifecycleLimit(ctx, container)
	if err != nil {
		return err
	}
	if limited {
		return fmt.Errorf(
			"%w: run 'devsy workspace up' to start the limited workspace",
			driver.ErrNotRunning,
		)
	}
	return d.resumeContainer(ctx, container, status)
}

func (d *dockerDriver) hasLifecycleLimit(
	ctx context.Context,
	details *config.ContainerDetails,
) (bool, error) {
	if netlimit.HasLimitNetwork(details) {
		return true, nil
	}
	project := details.Config.Labels[pkgconfig.ComposeProjectLabel]
	if project == "" {
		return false, nil
	}
	current, err := (netlimit.Compose{Docker: netlimit.HelperDocker{Helper: d.Docker}, Project: project}).Containers(
		ctx,
	)
	return current.Limited(), err
}

func (d *dockerDriver) resumeContainer(
	ctx context.Context,
	container *config.ContainerDetails,
	status config.ContainerStatus,
) error {
	switch status {
	case config.ContainerStatusDead, config.ContainerStatusRemoving:
		return fmt.Errorf(
			"%w: container %s is %q",
			docker.ErrContainerTerminal,
			container.ID,
			status,
		)
	case config.ContainerStatusPaused:
		return d.unpauseAndWait(ctx, container)
	case config.ContainerStatusRestarting:
		return d.waitForRestart(ctx, container)
	case config.ContainerStatusExited, config.ContainerStatusCreated:
		return d.restartAndWait(ctx, container, status)
	default:
		return fmt.Errorf(
			"%w: container %s is in unknown state %q",
			docker.ErrContainerTerminal,
			container.ID,
			status,
		)
	}
}

// restartAndWait starts the container and waits for it to be running,
// retrying up to containerRestartAttempts times. It aborts immediately when
// the container enters a terminal state.
func (d *dockerDriver) restartAndWait(
	ctx context.Context,
	container *config.ContainerDetails,
	status config.ContainerStatus,
) error {
	var lastErr error
	for attempt := 1; attempt <= containerRestartAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		log.Debugf(
			"restarting container %s (status=%s, attempt=%d/%d)",
			container.ID, status, attempt, containerRestartAttempts,
		)
		if lastErr = d.startAndWait(ctx, container.ID); lastErr == nil {
			log.Debugf("container %s is running", container.ID)
			return nil
		}
		if isTerminalOrContextError(lastErr) {
			return lastErr
		}
		log.Debugf("container %s restart attempt %d failed: %v", container.ID, attempt, lastErr)
	}

	return fmt.Errorf(
		"%w: container %s did not stay running after %d attempts: %w",
		docker.ErrContainerTerminal, container.ID, containerRestartAttempts, lastErr,
	)
}

func (d *dockerDriver) startAndWait(ctx context.Context, containerID string) error {
	if err := d.Docker.StartContainer(ctx, containerID); err != nil {
		return fmt.Errorf("start container: %w", err)
	}
	if err := d.Docker.WaitContainerRunning(ctx, containerID); err != nil {
		return fmt.Errorf("wait for container to be running: %w", err)
	}
	return nil
}

func isTerminalOrContextError(err error) bool {
	return errors.Is(err, docker.ErrContainerTerminal) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded)
}

// unpauseAndWait unpauses a paused container and waits for it to be running.
func (d *dockerDriver) unpauseAndWait(
	ctx context.Context,
	container *config.ContainerDetails,
) error {
	log.Debugf("unpausing container %s", container.ID)
	if err := d.Docker.UnpauseContainer(ctx, container.ID); err != nil {
		return fmt.Errorf("unpause container: %w", err)
	}
	if err := d.Docker.WaitContainerRunning(ctx, container.ID); err != nil {
		return fmt.Errorf("wait for container to be running: %w", err)
	}
	log.Debugf("container %s is running", container.ID)
	return nil
}

// waitForRestart lets the daemon finish an in-flight restart before acting:
// DockerHelper.StartContainer rejects containers still in the "restarting"
// state. Once the container settles, either it is already running or it has
// stopped again (ErrContainerExited) and needs an explicit start.
func (d *dockerDriver) waitForRestart(
	ctx context.Context,
	container *config.ContainerDetails,
) error {
	log.Debugf("container %s is restarting, waiting for a stable state", container.ID)
	err := d.Docker.WaitContainerRunning(ctx, container.ID)
	switch {
	case err == nil:
		log.Debugf("container %s is running", container.ID)
		return nil
	case errors.Is(err, docker.ErrContainerExited):
		return d.restartAndWait(ctx, container, config.ContainerStatusExited)
	default:
		return err
	}
}

// runLoggedDockerCommand runs a docker subcommand and streams its output to the info log.
func (d *dockerDriver) runLoggedDockerCommand(
	ctx context.Context,
	subcommand string,
	args []string,
) error {
	writer := log.Writer(log.LevelInfo)
	defer func() { _ = writer.Close() }()

	log.Debugf(
		"running docker %s command: command=%s, args=%s",
		subcommand,
		d.Docker.DockerCommand,
		strings.Join(args, " "),
	)
	tail := &outputTail{limit: outputTailBytes}
	out := io.MultiWriter(writer, tail)
	err := d.Docker.Run(ctx, args, docker.Streams{Stdout: out, Stderr: out})
	failure := describeDockerFailure(subcommand, err, tail.lastLine())
	if failure != nil && ctx.Err() != nil {
		return fmt.Errorf("%w: %w", ctx.Err(), failure)
	}
	return failure
}

const outputTailBytes = 2048

type outputTail struct {
	limit int
	data  []byte
}

func (t *outputTail) Write(p []byte) (int, error) {
	t.data = append(t.data, p...)
	if len(t.data) > t.limit {
		t.data = t.data[len(t.data)-t.limit:]
	}
	return len(p), nil
}

func (t *outputTail) lastLine() string {
	lines := strings.Split(strings.TrimSpace(string(t.data)), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func describeDockerFailure(subcommand string, err error, lastLine string) error {
	exit, ok := errors.AsType[*exec.ExitError](err)
	if !ok {
		return err
	}
	if lastLine == "" {
		return fmt.Errorf("docker %s: %s", subcommand, exit)
	}
	return fmt.Errorf("docker %s: %s: %s", subcommand, exit, lastLine)
}

func (d *dockerDriver) PushDevContainer(ctx context.Context, image string) error {
	args := []string{
		"push",
		image,
	}
	if err := d.runLoggedDockerCommand(ctx, "push", args); err != nil {
		return fmt.Errorf("push image: %w", err)
	}

	return nil
}

func (d *dockerDriver) TagDevContainer(ctx context.Context, image, tag string) error {
	args := []string{
		"tag",
		image,
		tag,
	}
	if err := d.runLoggedDockerCommand(ctx, "tag", args); err != nil {
		return fmt.Errorf("tag image: %w", err)
	}

	return nil
}

func (d *dockerDriver) CommitContainer(ctx context.Context, workspaceID, tag string) error {
	container, err := d.FindDevContainer(ctx, workspaceID)
	if err != nil {
		return err
	} else if container == nil {
		return fmt.Errorf("container not found: workspaceID=%s", workspaceID)
	}

	if err := d.checkSnapshotLimit(ctx, container); err != nil {
		return err
	}
	if d.Docker.IsWSLC() {
		return errors.New("WSL containers do not support snapshots: they have no commit command")
	}
	args := []string{"commit", "--change", "LABEL " + snapshotImageLabel, container.ID, tag}
	if err := d.runLoggedDockerCommand(ctx, "commit", args); err != nil {
		return fmt.Errorf("commit container %s: %w", container.ID, err)
	}

	return nil
}

func (d *dockerDriver) checkSnapshotLimit(
	ctx context.Context,
	details *config.ContainerDetails,
) error {
	limited, err := d.hasLifecycleLimit(ctx, details)
	if err != nil {
		return err
	}
	if limited {
		return errors.New("remove the workspace limit before creating a snapshot")
	}
	return nil
}

func (d *dockerDriver) DeleteDevContainer(ctx context.Context, workspaceId string) error {
	container, err := d.FindDevContainer(ctx, workspaceId)
	if err != nil {
		return err
	} else if container == nil {
		return nil
	}

	if err := d.stopBeforeRemoval(ctx, container); err != nil {
		log.Warnf("stop before delete failed for %s: %v", container.ID, err)
	}

	return d.Docker.Remove(ctx, container.ID)
}

func (d *dockerDriver) stopBeforeRemoval(
	ctx context.Context,
	container *config.ContainerDetails,
) error {
	status := container.State.Status
	switch status {
	case config.ContainerStatusRunning,
		config.ContainerStatusPaused,
		config.ContainerStatusRestarting:
		if status == config.ContainerStatusPaused && d.Docker.IsPodman() {
			if err := d.Docker.UnpauseContainer(ctx, container.ID); err != nil {
				return err
			}
		}
		return d.Docker.Stop(ctx, container.ID)
	default:
		return nil
	}
}

func (d *dockerDriver) StartDevContainer(ctx context.Context, workspaceId string) error {
	container, err := d.requireDevContainer(ctx, workspaceId)
	if err != nil {
		return err
	}

	if netlimit.HasLimitNetwork(container) {
		if err := netlimit.CheckStart(
			ctx,
			netlimit.HelperDocker{Helper: d.Docker},
			container.ID,
		); err != nil {
			return err
		}
	}
	return d.Docker.StartContainer(ctx, container.ID)
}

func (d *dockerDriver) StopDevContainer(ctx context.Context, workspaceId string) error {
	container, err := d.requireDevContainer(ctx, workspaceId)
	if err != nil {
		return err
	}

	return d.Docker.Stop(ctx, container.ID)
}

func (d *dockerDriver) InspectImage(
	ctx context.Context,
	imageName string,
) (*config.ImageDetails, error) {
	return d.Docker.InspectImage(ctx, imageName, true)
}

func (d *dockerDriver) InspectImageWithFallback(
	ctx context.Context,
	imageName string,
	fallback func() (*config.ImageDetails, error),
) (*config.ImageDetails, error) {
	return d.Docker.InspectImageWithFallback(ctx, imageName, fallback)
}

func (d *dockerDriver) GetImageTag(ctx context.Context, imageID string) (string, error) {
	return d.Docker.GetImageTag(ctx, imageID)
}

func (d *dockerDriver) GetDevContainerLogs(
	ctx context.Context,
	workspaceId string,
	stdout io.Writer,
	stderr io.Writer,
) error {
	container, err := d.requireDevContainer(ctx, workspaceId)
	if err != nil {
		return err
	}

	return d.Docker.GetContainerLogs(ctx, container.ID, stdout, stderr)
}

func (d *dockerDriver) ValidateRunImageDevContainer(
	params *driver.RunImageDevContainerParams,
) error {
	return runargs.Validate(
		runargs.DockerCompatible,
		params.ParsedConfig.RunArgs,
		params.LocalWorkspaceFolder,
	)
}

func (d *dockerDriver) RunImageDevContainer(
	ctx context.Context,
	params *driver.RunImageDevContainerParams,
) error {
	if err := d.ValidateRunImageDevContainer(params); err != nil {
		return err
	}

	if err := d.EnsureImage(ctx, params.Options); err != nil {
		return err
	}

	helper, err := d.DockerHelper()
	if err != nil {
		return err
	}

	args, err := d.buildRunArgs(params, helper)
	if err != nil {
		return err
	}

	writer := log.Writer(log.LevelInfo)
	defer func() { _ = writer.Close() }()

	if err := d.startContainer(ctx, params.LocalWorkspaceFolder, args, writer); err != nil {
		return err
	}

	return d.UpdateContainerUserUID(ctx, params.WorkspaceID, params.ParsedConfig, writer)
}

var _ driver.ImagePrefetcher = (*dockerDriver)(nil)

func (d *dockerDriver) PrefetchImage(ctx context.Context, image, platform string) error {
	return d.EnsureImage(ctx, &driver.RunOptions{Image: image, Platform: platform})
}

var (
	imageInspectPollInterval    = 500 * time.Millisecond
	imageInspectPollMaxAttempts = 20
	imageInspectAttemptTimeout  = 10 * time.Second
)

func (d *dockerDriver) EnsureImage(
	ctx context.Context,
	options *driver.RunOptions,
) error {
	log.Debugf("inspecting image: image=%s", options.Image)
	err := d.inspectImage(ctx, options)
	if err == nil {
		return nil
	}
	if !errors.Is(err, docker.ErrImageNotFound) {
		return fmt.Errorf("inspect image %s: %w", options.Image, err)
	}
	if options.ImageBuilt {
		// A devsy-built, locally-tagged image can never be resolved by a
		// registry pull: no registry has it, and a same-named external tag
		// would run an entirely different image than the one that was built.
		return fmt.Errorf("inspect image %s: %w", options.Image, err)
	}

	log.Debugf("image not found, pulling image: image=%s", options.Image)
	writer := log.Writer(log.LevelDebug)
	defer func() { _ = writer.Close() }()

	return d.Docker.Pull(ctx, docker.PullOptions{
		Image:    options.Image,
		Platform: options.Platform,
		Stdout:   writer,
		Stderr:   writer,
	})
}

// inspectImage inspects the given image; if options.ImageBuilt is true, it retries while the only failure is
// ErrImageNotFound, otherwise it returns immediately on any error.
func (d *dockerDriver) inspectImage(ctx context.Context, options *driver.RunOptions) error {
	if !options.ImageBuilt {
		_, err := d.Docker.InspectImage(ctx, options.Image, false)
		return err
	}
	return d.waitForLocalImage(ctx, options.Image)
}

// waitForLocalImage retries image-not-found failures up to a bounded number
// of attempts. Each inspection also has its own deadline so a stalled Docker
// CLI cannot block workspace startup indefinitely.
func (d *dockerDriver) waitForLocalImage(ctx context.Context, image string) error {
	var lastErr error
	for attempt := 1; attempt <= imageInspectPollMaxAttempts; attempt++ {
		if attempt > 1 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(imageInspectPollInterval):
			}
		}

		inspectCtx, cancel := context.WithTimeout(ctx, imageInspectAttemptTimeout)
		_, err := d.Docker.InspectImage(inspectCtx, image, false)
		cancel()
		if err == nil {
			return nil
		}
		if !errors.Is(err, docker.ErrImageNotFound) {
			return err
		}
		lastErr = err
	}
	return lastErr
}

func (d *dockerDriver) startContainer(
	ctx context.Context,
	dir string,
	args []string,
	writer io.Writer,
) error {
	log.Debugf(
		"running docker command: command=%s, args=%s, cwd=%s",
		d.Docker.DockerCommand,
		strings.Join(args, " "),
		dir,
	)

	logHostEnvOnce(ctx, d.Docker)
	logBindSources(args)

	stderr := subprocess.NewBuffer(
		secretmask.NewEnvironmentRedactor(append(os.Environ(), d.Docker.Environment...)),
	)
	err := d.Docker.RunWithDir(
		ctx,
		dir,
		args,
		docker.Streams{Stdout: writer, Stderr: io.MultiWriter(writer, stderr)},
	)
	if err != nil {
		log.Errorf(
			"docker container failed to start: error=%v, command=%s, args=%s, cwd=%s",
			err,
			d.Docker.DockerCommand,
			strings.Join(args, " "),
			dir,
		)
		if detail := strings.TrimSpace(stderr.String()); detail != "" {
			return fmt.Errorf("failed to start dev container: %w: %s", err, detail)
		}
		return fmt.Errorf("failed to start dev container: %w", err)
	}
	return nil
}
