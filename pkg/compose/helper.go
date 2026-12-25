package compose

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"

	"github.com/blang/semver/v4"
	composecli "github.com/compose-spec/compose-go/v2/cli"
	"github.com/compose-spec/compose-go/v2/dotenv"
	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/devsy-org/devsy/internal/livetee"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/docker"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/secretmask"
	"github.com/devsy-org/devsy/pkg/subprocess"
	"github.com/devsy-org/devsy/pkg/wslg"
)

const (
	goosWindows     = "windows"
	projectNameFlag = "--project-name"

	projectDirectoryFlag = "--project-directory"
)

var (
	legacyProjectNamePattern = regexp.MustCompile("[^a-z0-9]")
	projectNamePattern       = regexp.MustCompile("[^-_a-z0-9]")
	composeVersionPattern    = regexp.MustCompile(`(\d+\.\d+\.\d+)`)
)

func LoadDockerComposeProject(
	ctx context.Context,
	paths []string,
	envFiles []string,
) (*composetypes.Project, error) {
	return LoadDockerComposeProjectWithEnv(ctx, paths, envFiles, nil)
}

func LoadDockerComposeProjectWithEnv(
	ctx context.Context,
	paths, envFiles []string,
	candidates map[string]string,
) (*composetypes.Project, error) {
	if candidates != nil {
		if err := wslg.CheckCollisions(
			"process environment",
			os.Environ(),
			runtime.GOOS == goosWindows,
		); err != nil {
			return nil, err
		}
	}
	if err := wslg.ValidateEnvironment(candidates); err != nil {
		return nil, err
	}
	projectOptions, err := composecli.NewProjectOptions(
		paths,
		composecli.WithOsEnv,
		composecli.WithEnv(wslg.Pairs(candidates)),
		composecli.WithEnvFiles(envFiles...),
		checkWSLgEnvFiles(candidates),
		composecli.WithDotEnv,
		composecli.WithDefaultProfiles(),
	)
	if err != nil {
		return nil, err
	}

	return projectOptions.LoadProject(ctx)
}

type ComposeHelper struct {
	Command               string
	Version               string
	Args                  []string
	Docker                *docker.DockerHelper
	invocationEnvironment map[string]string
}

func NewComposeHelper(dockerHelper *docker.DockerHelper) (*ComposeHelper, error) {
	dockerCmd := dockerHelper.DockerCommand
	if dockerCmd == "" {
		dockerCmd = "docker"
	}

	type tryFunc func() (*ComposeHelper, error)

	if dockerHelper.GetRuntime().Name() == docker.RuntimeWSLC {
		return nil, errors.New(
			"WSL containers do not support Docker Compose yet: " +
				"use an image or Dockerfile dev container, or use Docker",
		)
	}

	var detectors []tryFunc
	if dockerHelper.GetRuntime().Name() == docker.RuntimePodman {
		detectors = []tryFunc{
			func() (*ComposeHelper, error) { return tryComposeSubcommand(dockerCmd) },
			func() (*ComposeHelper, error) { return tryDockerComposeV2(dockerCmd) },
		}
	} else {
		detectors = []tryFunc{
			func() (*ComposeHelper, error) { return tryDockerComposeV2(dockerCmd) },
			func() (*ComposeHelper, error) { return tryComposeSubcommand("podman") },
		}
	}

	for _, detect := range detectors {
		if helper, err := detect(); err == nil {
			helper.Docker = dockerHelper
			return helper, nil
		}
	}

	return nil, fmt.Errorf("docker compose or podman compose not installed")
}

// WithInvocationEnvironment leaves the shared provider helper unchanged.
func (h *ComposeHelper) WithInvocationEnvironment(env map[string]string) *ComposeHelper {
	clone := *h
	clone.Args = append([]string(nil), h.Args...)
	clone.invocationEnvironment = maps.Clone(env)
	return &clone
}

func checkWSLgEnvFiles(candidates map[string]string) composecli.ProjectOptionsFn {
	return func(options *composecli.ProjectOptions) error {
		if candidates == nil {
			return nil
		}
		// Parse each source with Compose's own dotenv parser so even shadowed and
		// empty assignments count. Service env_file is a different namespace.
		for _, file := range options.EnvFiles {
			env, err := dotenv.GetEnvFromFile(options.Environment, []string{file})
			if err != nil {
				return fmt.Errorf("cannot validate WSLg interpolation file %s", file)
			}
			if err := wslg.CheckCollisions(
				file,
				wslg.Pairs(env),
				runtime.GOOS == goosWindows,
			); err != nil {
				return err
			}
		}
		return nil
	}
}

// tryDockerComposeV2 checks if Docker Compose V2 is available and returns a ComposeHelper if so.
// The Compose V2 plugin can be installed on linux using
//
//	sudo curl -SL \
//	  https://github.com/docker/compose/releases/latest/download/docker-compose-linux-$(uname -m) \
//	  -o /usr/libexec/docker/cli-plugins/docker-compose
//
// sudo chmod +x /usr/libexec/docker/cli-plugins/docker-compose
// Docker Compose V2 requires the buildx plugin for building images and can be installed using
//
//	sudo curl -SL \
//	  https://github.com/docker/buildx/releases/latest/download/buildx-v0.30.1.linux-amd64 \
//	  -o /usr/libexec/docker/cli-plugins/docker-buildx
//
// sudo chmod +x /usr/libexec/docker/cli-plugins/docker-buildx.
func tryDockerComposeV2(dockerCmd string) (*ComposeHelper, error) {
	if exec.Command(dockerCmd, "compose").Run() != nil {
		return nil, fmt.Errorf("docker compose not available")
	}

	cmd := exec.Command(dockerCmd, "compose", "version", "--short")
	out, stderr, err := runCmdCapture(cmd)
	if len(stderr) > 0 {
		log.Warnf("%s: %s", strings.TrimSpace(string(stderr)), strings.TrimSpace(string(out)))
	}
	if err != nil {
		return nil, fmt.Errorf(
			"failed to get docker compose version %s: %w",
			strings.TrimSpace(string(stderr)),
			err,
		)
	}

	helper := &ComposeHelper{
		Command: dockerCmd,
		Version: strings.TrimSpace(string(out)),
		Args:    []string{"compose"},
	}

	bxOut, bxErrOut, bxErr := runCmdCapture(exec.Command(dockerCmd, "buildx", "version"))
	if len(bxErrOut) > 0 {
		log.Warnf("docker buildx printed to stderr: %s", strings.TrimSpace(string(bxErrOut)))
	}
	if bxErr != nil {
		// Gracefully handle missing buildx as users might only use compose for running existing images
		log.Warnf("docker buildx not available: %v (%s %s)",
			bxErr, strings.TrimSpace(string(bxOut)), strings.TrimSpace(string(bxErrOut)))
	}

	return helper, nil
}

func tryComposeSubcommand(dockerCmd string) (*ComposeHelper, error) {
	if _, err := exec.LookPath(dockerCmd); err != nil {
		return nil, fmt.Errorf("%s not found in PATH", dockerCmd)
	}

	if exec.Command(dockerCmd, "compose").Run() != nil {
		return nil, fmt.Errorf("%s compose not available", dockerCmd)
	}

	cmd := exec.Command(dockerCmd, "compose", "version", "--short")
	out, stderr, err := runCmdCapture(cmd)
	if len(stderr) > 0 {
		log.Warnf("%s: %s", strings.TrimSpace(string(stderr)), strings.TrimSpace(string(out)))
	}
	if err != nil {
		return nil, fmt.Errorf(
			"failed to get %s compose version %s: %w",
			dockerCmd,
			strings.TrimSpace(string(stderr)),
			err,
		)
	}

	parsed, parseErr := parseVersion(strings.TrimSpace(string(out)))
	if parseErr != nil {
		return nil, fmt.Errorf(
			"failed to parse %s compose version %q: %w",
			dockerCmd,
			strings.TrimSpace(string(out)),
			parseErr,
		)
	}

	return &ComposeHelper{
		Command: dockerCmd,
		Version: parsed.String(),
		Args:    []string{"compose"},
	}, nil
}

func (h *ComposeHelper) FindDevContainer(
	ctx context.Context,
	projectName, serviceName string,
) (*config.ContainerDetails, error) {
	containerIDs, err := h.Docker.FindContainer(ctx, []string{
		fmt.Sprintf("%s=%s", pkgconfig.ComposeProjectLabel, projectName),
		fmt.Sprintf("%s=%s", pkgconfig.ComposeServiceLabel, serviceName),
	})
	if err != nil {
		return nil, err
	} else if len(containerIDs) == 0 {
		return nil, nil
	}

	containerDetails, err := h.Docker.InspectContainers(ctx, containerIDs)
	if err != nil {
		return nil, err
	}

	for i := range containerDetails {
		if containerDetails[i].State.Status != config.ContainerStatusRemoving {
			return &containerDetails[i], nil
		}
	}

	return nil, nil
}

func (h *ComposeHelper) Run(
	ctx context.Context,
	args []string,
	streams docker.Streams,
) error {
	return h.RunWithOutput(ctx, args, streams, Output{})
}

type Output struct {
	Capture io.Writer
	Close   func() error
}

type captureWriter struct {
	mu   sync.Mutex
	next io.Writer
}

func (w *captureWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.next.Write(p)
}

func (h *ComposeHelper) RunWithOutput(
	ctx context.Context,
	args []string,
	streams docker.Streams,
	output Output,
) error {
	cmd := h.buildCmd(ctx, args...)
	cmd.Stdin = streams.Stdin
	tee := livetee.NewWithClose(io.Discard, nil, output.Close)
	redactor := secretmask.NewEnvironmentRedactor(cmd.Environ())
	stdout, stderr := tee.Writer(streams.Stdout), tee.Writer(streams.Stderr)
	if output.Capture != nil {
		capture := &captureWriter{next: output.Capture}
		stdout = io.MultiWriter(capture, stdout)
		stderr = io.MultiWriter(capture, stderr)
	}
	outStream := &subprocess.StreamingRedactingWriter{Next: stdout, Redactor: redactor}
	errStream := &subprocess.StreamingRedactingWriter{Next: stderr, Redactor: redactor}
	cmd.Stdout = outStream
	var stderrBuf strings.Builder
	cmd.Stderr = io.MultiWriter(&stderrBuf, errStream)
	err := cmd.Run()
	if err != nil && stderrBuf.Len() > 0 {
		err = fmt.Errorf("%s: %w", strings.TrimSpace(redactor.Redact(stderrBuf.String())), err)
	}
	return errors.Join(err, outStream.Flush(), errStream.Flush(), tee.Finish())
}

func (h *ComposeHelper) Stop(ctx context.Context, projectName string, args []string) error {
	_, err := runComposeCmd(h.teardownCmd(ctx, projectName, args, "stop"))
	return err
}

func (h *ComposeHelper) Remove(
	ctx context.Context,
	projectName string,
	args []string,
	removeVolumes bool,
) error {
	command := []string{"down"}
	if removeVolumes {
		command = append(command, "--volumes")
	}

	_, err := runComposeCmd(h.teardownCmd(ctx, projectName, args, command...))
	return err
}

func (h *ComposeHelper) GetDefaultImage(projectName, serviceName string) (string, error) {
	version, err := parseVersion(h.Version)
	if err != nil {
		return "", err
	}

	earlierVersion, err := semver.New("2.8.0")
	if err != nil {
		return "", err
	}

	if version.Compare(*earlierVersion) == -1 {
		return fmt.Sprintf("%s_%s", projectName, serviceName), nil
	}

	return fmt.Sprintf("%s-%s", projectName, serviceName), nil
}

func (h *ComposeHelper) FindProjectFiles(
	ctx context.Context,
	projectName string,
) ([]string, error) {
	buildArgs := []string{projectNameFlag, projectName}
	buildArgs = append(buildArgs, "ls", "-a", "--filter", "name="+projectName, "--format", "json")

	rawOut, err := runComposeCmd(h.buildCmd(ctx, buildArgs...))
	if err != nil {
		return nil, err
	}

	type composeOutput struct {
		Name        string
		Status      string
		ConfigFiles string
	}
	var composeOutputs []composeOutput
	if err := json.Unmarshal(rawOut, &composeOutputs); err != nil {
		return nil, fmt.Errorf("parse compose output: %w", err)
	}

	// no compose project found
	if len(composeOutputs) == 0 {
		return nil, nil
	}

	// Parse project files of first match
	projectFiles := strings.Split(composeOutputs[0].ConfigFiles, ",")
	return projectFiles, nil
}

func (h *ComposeHelper) GetProjectName(runnerID string) string {
	// Check for project name override - https://docs.docker.com/compose/how-tos/project-name/
	if projectNameOverride := os.Getenv("COMPOSE_PROJECT_NAME"); projectNameOverride != "" {
		return projectNameOverride
	}
	return h.toProjectName(runnerID)
}

// SanitizeProjectName exposes toProjectName's compose-version-aware
// sanitization for callers outside this package (e.g. the devsy runner id
// fallback for compose project names).
func (h *ComposeHelper) SanitizeProjectName(name string) string {
	return h.toProjectName(name)
}

func (h *ComposeHelper) teardownCmd(
	ctx context.Context,
	projectName string,
	args []string,
	command ...string,
) *exec.Cmd {
	args = slices.Clone(args)
	directory := ""
	if i := slices.Index(args, projectDirectoryFlag); i >= 0 && i+1 < len(args) &&
		h.isPodmanCompose(ctx) {
		directory = args[i+1]
		args = slices.Delete(args, i, i+2)
	}

	cmd := h.buildCmd(ctx, slices.Concat([]string{projectNameFlag, projectName}, args, command)...)
	if info, err := os.Stat(directory); err == nil && info.IsDir() {
		cmd.Dir = directory
	}
	return cmd
}

func (h *ComposeHelper) isPodmanCompose(ctx context.Context) bool {
	out, err := h.buildCmd(ctx, "version").CombinedOutput()
	return err == nil && strings.Contains(string(out), "podman-compose")
}

func (h *ComposeHelper) toProjectName(projectName string) string {
	useNewProjectNameFormat, _ := h.useNewProjectName()
	if !useNewProjectNameFormat {
		return legacyProjectNamePattern.ReplaceAllString(strings.ToLower(projectName), "")
	}

	return projectNamePattern.ReplaceAllString(strings.ToLower(projectName), "")
}

func runComposeCmd(cmd *exec.Cmd) ([]byte, error) {
	out, stderr, err := runCmdCapture(cmd)
	if len(stderr) > 0 {
		log.Warnf("%s: %s", strings.TrimSpace(string(stderr)), strings.TrimSpace(string(out)))
	}
	if err != nil {
		return out, fmt.Errorf("%s: %w", strings.TrimSpace(string(stderr)), err)
	}
	return out, nil
}

func (h *ComposeHelper) buildCmd(ctx context.Context, args ...string) *exec.Cmd {
	var allArgs []string
	allArgs = append(allArgs, h.Args...)
	allArgs = append(allArgs, args...)
	//nolint:gosec // G204: command and args come from trusted provider config
	cmd := exec.CommandContext(ctx, h.Command, allArgs...)
	if h.Docker != nil && h.Docker.Environment != nil {
		cmd.Env = append(os.Environ(), h.Docker.Environment...)
	}
	if h.invocationEnvironment != nil {
		if cmd.Env == nil {
			cmd.Env = os.Environ()
		}
		cmd.Env = wslg.Overlay(cmd.Env, h.invocationEnvironment, runtime.GOOS == goosWindows)
	}
	return cmd
}

// runCmdCapture runs the provided command, capturing stdout and stderr separately.
func runCmdCapture(cmd *exec.Cmd) ([]byte, []byte, error) {
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	out, err := cmd.Output()
	return out, stderrBuf.Bytes(), err
}

// parseVersion extracts and parses the semver portion from version strings.
// Handles non-standard formats like Ubuntu packages (2.37.1+ds1-0ubuntu2~24.04.1)
// and desktop versions (2.40.3-desktop.1) by extracting only major.minor.patch.
func parseVersion(version string) (semver.Version, error) {
	version = strings.TrimPrefix(version, "v")
	matches := composeVersionPattern.FindStringSubmatch(strings.TrimSpace(version))
	if len(matches) < 2 {
		return semver.Version{}, fmt.Errorf("invalid version format: %s", version)
	}
	return semver.Parse(matches[1])
}

func (h *ComposeHelper) useNewProjectName() (bool, error) {
	version, err := parseVersion(h.Version)
	if err != nil {
		return false, err
	}

	earlierVersion, err := semver.New("1.12.0")
	if err != nil {
		return false, err
	}

	if version.Compare(*earlierVersion) == -1 {
		return false, nil
	}

	return true, nil
}
