package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/devsy-org/devsy/internal/envfile"
	"github.com/devsy-org/devsy/internal/fscopy"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

const (
	DockerlessEnvVar          = "DOCKERLESS"
	DockerlessContextEnvVar   = "DOCKERLESS_CONTEXT"
	DockerlessDockerfileEnv   = "DOCKERLESS_DOCKERFILE"
	DockerlessTargetEnvVar    = "DOCKERLESS_TARGET"
	DockerlessBuildArgsEnvVar = "DOCKERLESS_BUILD_ARGS"
	DefaultImageConfigPath    = "/kaniko/image.json"
	DockerlessCredentialsPath = "/kaniko/.docker" // #nosec G101 -- not a credential
	previousImageConfigPath   = config.PreviousDockerlessDir + "/image.json"
	kanikoExecutor            = "/kaniko/executor"
	kanikoImageLayout         = "/kaniko/image-layout"
	kanikoWorkingDir          = "/workspace"
	ldconfigPath              = "/sbin/ldconfig"
	trueValue                 = "true"
)

// dockerlessIgnorePaths are the paths a build must neither delete nor overwrite.
var dockerlessIgnorePaths = []string{
	"/busybox",
	"/workspaces",
	"/etc/envfile.json",
	"/etc/resolv.conf",
	"/product_uuid",
}

type ConfigureCredentialsFunc func(context.Context) (string, error)

type DockerlessBuildOptions struct {
	Context                  context.Context
	SetupInfo                *config.Result
	DockerlessOptions        *provider2.ProviderDockerlessOptions
	ImageConfigOutput        string
	Debug                    bool
	ConfigureCredentialsFunc ConfigureCredentialsFunc
}

func IsDockerlessEnabled() bool {
	return os.Getenv(DockerlessEnvVar) == trueValue
}

func GetDockerlessBuildContext() string {
	return os.Getenv(DockerlessContextEnvVar)
}

func ImageConfigExists(path string) bool {
	//nolint:gosec // paths come from the internal agent layout
	_, err := os.Stat(path)
	return err == nil
}

// DockerlessImageBuilt reports whether this or the previous builder image has built the
// container already.
func DockerlessImageBuilt(imageConfigPath string) bool {
	return ImageConfigExists(imageConfigPath) || ImageConfigExists(previousImageConfigPath)
}

func DockerlessBuild(opts DockerlessBuildOptions) error {
	if err := validateBuildOptions(opts); err != nil {
		return err
	}

	if !shouldBuild(opts) {
		return nil
	}
	if err := checkBuilder(kanikoExecutor); err != nil {
		return err
	}

	return executeBuild(opts)
}

// checkBuilder fails for workspaces that were created with the previous builder image.
func checkBuilder(executor string) error {
	if _, err := os.Stat(executor); err != nil {
		return fmt.Errorf(
			"the workspace's builder image has no kaniko, recreate the workspace with "+
				"`devsy workspace up --recreate`: %w",
			err,
		)
	}
	return nil
}

func restoreWorkingDir(path string) {
	//nolint:gosec // every user of the container has to be able to enter it
	if err := os.MkdirAll(path, 0o755); err != nil {
		log.Warnf("restore the builder's working directory %s: %v", path, err)
	}
}

func executeBuild(opts DockerlessBuildOptions) error {
	buildContext := GetDockerlessBuildContext()
	if err := prepareBuildDirectory(buildContext); err != nil {
		return err
	}
	defer cleanupBuildDirectory(buildContext)

	binaryPath, err := os.Executable()
	if err != nil {
		return err
	}

	cleanup := setupDockerCredentials(opts)
	return buildAndApplyContainerEnv(cleanup, func() error {
		args, err := buildDockerlessArgs(binaryPath, opts)
		if err != nil {
			return err
		}
		err = runDockerlessBuild(opts.Context, args, opts.Debug)
		restoreWorkingDir(kanikoWorkingDir)
		if err != nil {
			return err
		}
		refreshLinkerCache(opts.Context, ldconfigPath)
		return saveImageConfig(kanikoImageLayout, opts.ImageConfigOutput)
	}, func() error {
		return applyContainerEnv(opts.ImageConfigOutput)
	})
}

func buildAndApplyContainerEnv(
	cleanup func(),
	build func() error,
	applyImageEnv func() error,
) error {
	// Keep a fallback for a panic while building, without restoring the builder's
	// environment a second time after the image environment has been applied.
	defer func() {
		if cleanup != nil {
			cleanup()
		}
	}()

	buildErr := build()
	if cleanup != nil {
		finishCleanup := cleanup
		cleanup = nil
		finishCleanup()
	}
	if buildErr != nil {
		return buildErr
	}

	return applyImageEnv()
}

func validateBuildOptions(opts DockerlessBuildOptions) error {
	if opts.SetupInfo == nil {
		return fmt.Errorf("setup info is required for dockerless build")
	}
	if opts.DockerlessOptions == nil {
		return fmt.Errorf("dockerless options are required for dockerless build")
	}
	if opts.Context == nil {
		return fmt.Errorf("context is required for dockerless build")
	}
	return nil
}

func shouldBuild(opts DockerlessBuildOptions) bool {
	if !IsDockerlessEnabled() {
		return false
	}

	if DockerlessImageBuilt(opts.ImageConfigOutput) {
		log.Debugf("skip dockerless build, because container was built already")
		return false
	}

	buildContext := GetDockerlessBuildContext()
	if buildContext == "" {
		log.Debugf("build context is missing for dockerless build")
		return false
	}

	return true
}

func prepareBuildDirectory(buildContext string) error {
	fallbackDir := filepath.Join(
		config.DevsyDockerlessBuildInfoFolder,
		config.DevsyContextFeatureFolder,
	)
	buildInfoDir := filepath.Join(buildContext, config.DevsyContextFeatureFolder)

	if _, err := os.Stat(buildInfoDir); os.IsNotExist(err) {
		if err := fscopy.RenameDirectory(fallbackDir, buildInfoDir); err != nil {
			return fmt.Errorf("rename dir: %w", err)
		}

		if _, err := os.Stat(buildInfoDir); err != nil {
			return fmt.Errorf("couldn't find build dir %s: %w", buildInfoDir, err)
		}
	}

	return nil
}

func setupDockerCredentials(opts DockerlessBuildOptions) func() {
	if opts.DockerlessOptions.DisableDockerCredentials == trueValue {
		log.Debugf("docker credentials disabled via DisableDockerCredentials option")
		return nil
	}

	if opts.ConfigureCredentialsFunc == nil {
		return nil
	}

	ctx, cancel := context.WithCancel(opts.Context)
	originalPath := os.Getenv("PATH")
	originalDockerConfig := os.Getenv("DOCKER_CONFIG")
	dockerCredentialsDir, err := opts.ConfigureCredentialsFunc(ctx)
	if err != nil {
		cancel()
		_ = os.Setenv("PATH", originalPath)
		if originalDockerConfig != "" {
			_ = os.Setenv("DOCKER_CONFIG", originalDockerConfig)
		} else {
			_ = os.Unsetenv("DOCKER_CONFIG")
		}
		log.Warnf(
			"failed to configure docker credentials, private registries may not work: %v",
			err,
		)
		return nil
	}

	return func() {
		cancel()
		if originalDockerConfig != "" {
			_ = os.Setenv("DOCKER_CONFIG", originalDockerConfig)
		} else {
			_ = os.Unsetenv("DOCKER_CONFIG")
		}
		_ = os.Setenv("PATH", originalPath)
		_ = os.RemoveAll(dockerCredentialsDir)
	}
}

func cleanupBuildDirectory(buildContext string) {
	fallbackDir := filepath.Join(
		config.DevsyDockerlessBuildInfoFolder,
		config.DevsyContextFeatureFolder,
	)
	buildInfoDir := filepath.Join(buildContext, config.DevsyContextFeatureFolder)

	_ = os.RemoveAll(fallbackDir)
	if err := fscopy.RenameDirectory(buildInfoDir, fallbackDir); err != nil {
		log.Debugf("error renaming dir %s: %v", buildInfoDir, err)
	}
}

func buildDockerlessArgs(binaryPath string, opts DockerlessBuildOptions) ([]string, error) {
	args := []string{
		"--force", // kaniko does not recognize every container runtime
		"--dockerfile", os.Getenv(DockerlessDockerfileEnv),
		"--context", GetDockerlessBuildContext(),
		"--no-push",
		"--oci-layout-path", kanikoImageLayout,
		// The container keeps running on the result.
		"--pre-cleanup",
		"--materialize",
		"--single-snapshot",
		"--snapshot-mode", "redo",
		"--use-new-run",
		"--image-fs-extract-retry", "3",
		"--ignore-path", binaryPath,
	}
	for _, path := range dockerlessIgnorePaths {
		args = append(args, "--ignore-path", path)
	}
	if target := os.Getenv(DockerlessTargetEnvVar); target != "" {
		args = append(args, "--target", target)
	}
	imageBuildArgs, err := parseDockerlessBuildArgs(os.Getenv(DockerlessBuildArgsEnvVar))
	if err != nil {
		return nil, err
	}
	args = append(args, imageBuildArgs...)
	args = append(args, parseIgnorePaths(opts.DockerlessOptions.IgnorePaths)...)
	args = append(args, "--build-arg", "TARGETOS="+runtime.GOOS)
	args = append(args, "--build-arg", "TARGETARCH="+runtime.GOARCH)

	if opts.DockerlessOptions.RegistryCache != "" {
		log.Debugf(
			"appending registry cache to dockerless build arguments: %v",
			opts.DockerlessOptions.RegistryCache,
		)
		args = append(
			args,
			"--cache",
			"--cache-copy-layers",
			"--no-push-cache",
			"--cache-repo", opts.DockerlessOptions.RegistryCache,
		)
	}

	return append(args, workspaceIgnorePaths(opts.SetupInfo)...), nil
}

func workspaceIgnorePaths(setupInfo *config.Result) []string {
	var args []string
	if setupInfo.SubstitutionContext.ContainerWorkspaceFolder != "" {
		args = append(
			args,
			"--ignore-path",
			setupInfo.SubstitutionContext.ContainerWorkspaceFolder,
		)
	}
	for _, m := range setupInfo.MergedConfig.Mounts {
		if m.Target != "" {
			if files, err := os.ReadDir(m.Target); err == nil && len(files) > 0 {
				args = append(args, "--ignore-path", m.Target)
			}
		}
	}
	return args
}

func parseDockerlessBuildArgs(raw string) ([]string, error) {
	if raw == "" {
		return nil, nil
	}
	var buildArgs []string
	if err := json.Unmarshal([]byte(raw), &buildArgs); err != nil {
		return nil, fmt.Errorf("parse build args: %w", err)
	}
	args := make([]string, 0, 2*len(buildArgs))
	for _, arg := range buildArgs {
		args = append(args, "--build-arg", arg)
	}
	return args, nil
}

func parseIgnorePaths(ignorePaths string) []string {
	if strings.TrimSpace(ignorePaths) == "" {
		return nil
	}

	var retPaths []string
	for s := range strings.SplitSeq(ignorePaths, ",") {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			continue
		}
		retPaths = append(retPaths, "--ignore-path", trimmed)
	}

	return retPaths
}

func runDockerlessBuild(ctx context.Context, args []string, debug bool) error {
	errWriter := log.Writer(log.LevelInfo)
	defer func() { _ = errWriter.Close() }()

	var stderrBuf bytes.Buffer
	stderrWriter := io.MultiWriter(errWriter, &stderrBuf)

	//nolint:gosec // command is built from the agent configuration by design
	cmd := exec.CommandContext(ctx, kanikoExecutor, args...)
	if debug {
		debugWriter := log.Writer(log.LevelDebug)
		defer func() { _ = debugWriter.Close() }()
		cmd.Stdout = debugWriter
	}

	cmd.Stderr = stderrWriter
	cmd.Env = os.Environ()

	log.Debugf(
		"starting dockerless build: %s %s",
		kanikoExecutor,
		strings.Join(args, " "),
	)
	if err := cmd.Run(); err != nil {
		stderrOutput := strings.TrimSpace(stderrBuf.String())
		return fmt.Errorf("dockerless build failed: %w: stderr: %s", err, stderrOutput)
	}

	log.Debugf("dockerless build completed")
	return nil
}

// refreshLinkerCache makes libraries loadable that the container runtime mounted before the
// build, such as the NVIDIA driver. The build deleted their links and cache entries.
func refreshLinkerCache(ctx context.Context, ldconfig string) {
	if _, err := os.Stat(ldconfig); err != nil {
		return
	}
	// #nosec G204 -- ldconfig is a fixed path
	if out, err := exec.CommandContext(ctx, ldconfig).CombinedOutput(); err != nil {
		log.Warnf("refresh linker cache: %v: %s", err, out)
	}
}

func readImageConfig(imageConfigPath string) (*v1.ConfigFile, error) {
	// #nosec G304 G703 -- imageConfigPath is controlled by the application, not user input
	rawConfig, err := os.ReadFile(imageConfigPath)
	if err != nil {
		return nil, err
	}

	configFile := &v1.ConfigFile{}
	if err := json.Unmarshal(rawConfig, configFile); err != nil {
		return nil, fmt.Errorf("parse container config: %w", err)
	}
	return configFile, nil
}

func applyContainerEnv(imageConfigPath string) error {
	configFile, err := readImageConfig(imageConfigPath)
	if err != nil {
		return err
	}

	envfile.MergeAndApply(config.ListToObject(configFile.Config.Env))
	return nil
}
