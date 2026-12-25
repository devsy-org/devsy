package delivery

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/version"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
)

var _ AgentDelivery = (*LocalDockerDelivery)(nil)

const (
	defaultDockerCmd = "docker"
	podmanCmd        = "podman"
	volumePrefix     = "devsy-agent-"
	volumeMountPath  = "/opt/devsy"

	// cmdRun / flagRM build throwaway helper-container invocations.
	cmdRun = "run"
	flagRM = "--rm"
)

type LocalDockerDelivery struct {
	DockerCommand   string
	Runtime         docker.RuntimeName
	Environment     []string
	HelperImage     string
	ExpectedVersion string
}

func (d *LocalDockerDelivery) Phase() DeliveryPhase {
	return PhasePreStart
}

func (d *LocalDockerDelivery) DeliverPreStart(ctx context.Context, opts PreStartOptions) error {
	if opts.BinarySource == nil {
		return fmt.Errorf("binary source is required for local docker delivery")
	}
	if err := rejectAgentMountConflicts(opts.RunOptions); err != nil {
		return err
	}

	volumeName := volumePrefix + opts.WorkspaceID

	isNewVolume := !d.volumeExists(ctx, volumeName)

	labels := pkgconfig.DockerVolumeLabels(opts.WorkspaceID, pkgconfig.VolumeRoleAgent)
	if err := d.createVolume(ctx, volumeName, labels); err != nil {
		return fmt.Errorf("create agent volume: %w", err)
	}

	deliver := d.ensureCurrentBinary
	if isNewVolume {
		deliver = d.fillVolume
	}
	if err := deliver(ctx, volumeName, opts.BinarySource, opts.Arch); err != nil {
		return err
	}

	opts.RunOptions.Mounts = append(opts.RunOptions.Mounts, &config.Mount{
		Type:   "volume",
		Source: volumeName,
		Target: volumeMountPath,
	})

	if opts.RunOptions.Env == nil {
		opts.RunOptions.Env = make(map[string]string)
	}
	opts.RunOptions.Env[pkgconfig.EnvAgentPath] = volumeMountPath + "/" + binaryName()

	return nil
}

func rejectAgentMountConflicts(run *driver.RunOptions) error {
	if mount := run.WorkspaceMount; mount != nil && isAgentMountTarget(mount.Target) {
		return fmt.Errorf("agent mount target %s is already in use", volumeMountPath)
	}
	for _, mount := range run.Mounts {
		if mount != nil && isAgentMountTarget(mount.Target) {
			return fmt.Errorf("agent mount target %s is already in use", volumeMountPath)
		}
	}

	return nil
}

func isAgentMountTarget(target string) bool {
	cleaned := path.Clean(target)
	return cleaned == volumeMountPath || strings.HasPrefix(cleaned, volumeMountPath+"/")
}

func (d *LocalDockerDelivery) DeliverPostStart(_ context.Context, _ PostStartOptions) error {
	return fmt.Errorf("LocalDockerDelivery does not support post-start delivery")
}

// only labeled devsy-managed volumes and the canonical agent volume are
// removed.
func (d *LocalDockerDelivery) Cleanup(ctx context.Context, workspaceID string) error {
	volumes, err := d.listManagedVolumes(ctx, workspaceID)
	if err != nil {
		return err
	}
	var errs []error
	volumes = append(volumes, volumePrefix+workspaceID)
	slices.Sort(volumes)
	for _, name := range slices.Compact(volumes) {
		if err := d.removeVolume(ctx, name); err != nil {
			errs = append(errs, err)
			continue
		}
		log.Debugf("removed devsy-managed volume: %s", name)
	}
	return errors.Join(errs...)
}

func (d *LocalDockerDelivery) ensureCurrentBinary(
	ctx context.Context,
	volumeName string,
	binarySource BinarySourceFunc,
	arch string,
) error {
	expected := d.expectedVersion()
	actual := d.detectVolumeVersion(ctx, volumeName)

	if actual != "" && actual == expected {
		log.Debugf(
			"remote agent version matches expected version %s, skipping delivery",
			expected,
		)
		return nil
	}

	if actual != "" {
		log.Debugf("upgraded remote agent from %s to %s", actual, expected)
	}

	return d.fillVolume(ctx, volumeName, binarySource, arch)
}

func (d *LocalDockerDelivery) fillVolume(
	ctx context.Context,
	volumeName string,
	binarySource BinarySourceFunc,
	arch string,
) error {
	if err := d.populateVolume(ctx, volumeName, binarySource, arch); err != nil {
		if removeErr := d.removeVolume(ctx, volumeName); removeErr != nil {
			log.Debugf("failed to clean up volume after populate failure: %v", removeErr)
		}
		return fmt.Errorf("populate agent volume: %w", err)
	}
	return nil
}

func (d *LocalDockerDelivery) createVolume(
	ctx context.Context,
	name string,
	labels map[string]string,
) error {
	args := append([]string{"volume", "create"}, pkgconfig.LabelArgs(labels)...)
	args = append(args, name)
	return runDockerCLI(ctx, d.cmd(ctx, args...))
}

func (d *LocalDockerDelivery) helperImageName() string {
	return pkgconfig.HelperImage(d.HelperImage)
}

func (d *LocalDockerDelivery) expectedVersion() string {
	if d.ExpectedVersion != "" {
		return d.ExpectedVersion
	}
	return version.GetVersion()
}

func (d *LocalDockerDelivery) detectVolumeVersion(ctx context.Context, volumeName string) string {
	if d.isPodman() {
		version, err := d.detectVolumeVersionFromMount(ctx, volumeName)
		if err == nil {
			return version
		}
		log.Debugf("containerless Podman agent version detection failed; trying helper: %v", err)
	}
	return d.detectVolumeVersionWithHelper(ctx, volumeName)
}

func (d *LocalDockerDelivery) detectVolumeVersionFromMount(
	ctx context.Context,
	volumeName string,
) (string, error) {
	mountpoint, err := d.volumeMountpoint(ctx, volumeName)
	if err != nil {
		return "", err
	}
	binaryPath := filepath.Join(mountpoint, binaryName())
	if _, err := os.Stat(binaryPath); errors.Is(err, os.ErrNotExist) {
		return "", nil
	} else if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return d.detectVolumeVersionViaUnshare(ctx, binaryPath)
		}
		return "", err
	}
	return d.detectBinaryVersion(ctx, binaryPath)
}

func (d *LocalDockerDelivery) detectBinaryVersion(
	ctx context.Context,
	binaryPath string,
) (string, error) {
	cmd := exec.CommandContext(
		ctx,
		binaryPath,
		"--version",
	) // #nosec G204 -- path comes from inspected volume
	out, err := cmd.Output()
	if err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	if errors.Is(err, os.ErrPermission) {
		return d.detectVolumeVersionViaUnshare(ctx, binaryPath)
	}
	return "", err
}

func (d *LocalDockerDelivery) detectVolumeVersionViaUnshare(
	ctx context.Context,
	binaryPath string,
) (string, error) {
	result, err := runCaptured(ctx, d.cmd(ctx, "unshare", binaryPath, "--version"))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(result.Stdout), nil
}

func (d *LocalDockerDelivery) detectVolumeVersionWithHelper(
	ctx context.Context,
	volumeName string,
) string {
	binaryPath := volumeMountPath + "/" + binaryName()
	script := fmt.Sprintf(
		`[ -x "%s" ] && "%s" --version 2>/dev/null || true`,
		binaryPath, binaryPath,
	)
	args := []string{
		cmdRun, flagRM,
		"-v", volumeName + ":" + volumeMountPath,
		d.helperImageName(),
		"sh", "-c", script,
	}

	result, err := runCaptured(ctx, d.cmd(ctx, args...))
	if err != nil {
		log.Debugf("failed to detect agent version in volume: %v", err)
		return ""
	}
	return strings.TrimSpace(result.Stdout)
}

func (d *LocalDockerDelivery) populateVolume(
	ctx context.Context,
	volumeName string,
	binarySource BinarySourceFunc,
	arch string,
) error {
	binary, err := binarySource(ctx, arch)
	if err != nil {
		return fmt.Errorf("acquire binary: %w", err)
	}
	defer func() { _ = binary.Close() }()

	data, err := io.ReadAll(binary)
	if err != nil {
		return fmt.Errorf("read binary: %w", err)
	}

	if d.isPodman() {
		return d.populatePodmanVolume(ctx, volumeName, data)
	}
	err = d.populateVolumeWithHelper(ctx, volumeName, bytes.NewReader(data))
	if err == nil {
		return nil
	}
	log.Debugf("helper container populate failed, trying direct copy: %v", err)

	return d.populateVolumeDirectCopy(ctx, volumeName, data)
}

func (d *LocalDockerDelivery) populatePodmanVolume(
	ctx context.Context,
	volumeName string,
	data []byte,
) error {
	directErr := d.populateVolumeDirectCopy(ctx, volumeName, data)
	if directErr == nil {
		return nil
	}
	log.Debugf("containerless Podman agent population failed; trying helper: %v", directErr)
	helperErr := d.populateVolumeWithHelper(ctx, volumeName, bytes.NewReader(data))
	if helperErr == nil {
		return nil
	}
	return fmt.Errorf(
		"podman direct copy failed: %w; helper fallback failed: %v",
		directErr,
		helperErr,
	)
}

func (d *LocalDockerDelivery) populateVolumeWithHelper(
	ctx context.Context,
	volumeName string,
	binary io.Reader,
) error {
	containerName := "devsy-agent-init-" + volumeName
	script := fmt.Sprintf(
		"cat > %s/%s && chmod 755 %s/%s",
		volumeMountPath, binaryName(), volumeMountPath, binaryName(),
	)
	args := []string{
		cmdRun, flagRM,
		"--name", containerName,
		"-v", volumeName + ":" + volumeMountPath,
		"-i",
		d.helperImageName(),
		"sh", "-c", script,
	}

	cmd := d.cmd(ctx, args...)
	cmd.Stdin = binary

	return runDockerCLI(ctx, cmd)
}

// populateVolumeDirectCopy writes the agent binary to a volume mountpoint the
// host can write directly (docker, or rootful podman). Podman rootless
// volumes are not directly writable by the host.
func (d *LocalDockerDelivery) populateVolumeDirectCopy(
	ctx context.Context,
	volumeName string,
	data []byte,
) error {
	mountpoint, err := d.volumeMountpoint(ctx, volumeName)
	if err != nil {
		return fmt.Errorf("inspect volume mountpoint: %w", err)
	}

	destPath := filepath.Join(mountpoint, binaryName())

	if err := writeBinaryDirect(destPath, data); err == nil {
		return nil
	} else if !d.isPodman() || !errors.Is(err, os.ErrPermission) {
		return fmt.Errorf("write binary to volume: %w", err)
	}

	return d.populateVolumeViaUnshare(ctx, destPath, data)
}

// writeBinaryDirect writes the agent binary to a volume mountpoint the host
// can write directly (docker, or rootful podman).
func writeBinaryDirect(destPath string, data []byte) error {
	if err := os.WriteFile(destPath, data, 0o600); err != nil {
		return fmt.Errorf("write binary to volume: %w", err)
	}

	return os.Chmod(destPath, 0o755) // #nosec G302 -- agent binary must be executable
}

func (d *LocalDockerDelivery) populateVolumeViaUnshare(
	ctx context.Context,
	destPath string,
	data []byte,
) error {
	cmd := d.cmd(ctx, "unshare", "sh", "-c", `cat > "$1" && chmod 755 "$1"`, "--", destPath)
	cmd.Stdin = bytes.NewReader(data)

	result, err := runCaptured(ctx, cmd)
	if err != nil {
		return fmt.Errorf("podman unshare write failed: %s: %w", capturedOutput(result), err)
	}
	return nil
}

func (d *LocalDockerDelivery) isPodman() bool {
	if d.Runtime != "" {
		return d.Runtime == docker.RuntimePodman
	}
	return docker.DetectRuntime(d.dockerCommand()).Name() == docker.RuntimePodman
}

func (d *LocalDockerDelivery) volumeMountpoint(
	ctx context.Context,
	volumeName string,
) (string, error) {
	result, err := runCaptured(ctx, d.cmd(
		ctx, "volume", "inspect",
		"--format", "{{.Mountpoint}}",
		volumeName,
	))
	if err != nil {
		return "", fmt.Errorf("%s: %w", capturedOutput(result), err)
	}
	return strings.TrimSpace(result.Stdout), nil
}

// removeVolume force-removes a single named volume. It is safe to call for a
// non-existent volume since removal is forced.
func (d *LocalDockerDelivery) removeVolume(ctx context.Context, name string) error {
	return runDockerCLI(ctx, d.cmd(ctx, "volume", "rm", "-f", name))
}

// listManagedVolumes returns the names of devsy-managed volumes owned by the
// given workspace, identified by labels. Only labeled volumes are returned, so
// foreign (user-created) volumes are never included.
func (d *LocalDockerDelivery) listManagedVolumes(
	ctx context.Context,
	workspaceID string,
) ([]string, error) {
	result, err := runCaptured(ctx, d.cmd(ctx,
		"volume", "ls", "--quiet",
		"--filter", "label="+pkgconfig.DockerManagedLabel+"="+pkgconfig.LabelValueTrue,
		"--filter", "label="+pkgconfig.DockerWorkspaceIDLabel+"="+workspaceID,
	))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", capturedOutput(result), err)
	}
	var names []string
	for line := range strings.SplitSeq(strings.TrimSpace(result.Stdout), "\n") {
		if name := strings.TrimSpace(line); name != "" {
			names = append(names, name)
		}
	}
	return names, nil
}

func (d *LocalDockerDelivery) cmd(ctx context.Context, args ...string) *exec.Cmd {
	return dockerCLI(ctx, d.dockerCommand(), d.Environment, args...)
}

func (d *LocalDockerDelivery) dockerCommand() string {
	if d.DockerCommand != "" {
		return d.DockerCommand
	}
	return defaultDockerCmd
}

func binaryName() string {
	return pkgconfig.ContainerDevsyHelperLocation[len("/usr/local/bin/"):]
}
