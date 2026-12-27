package docker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"

	"github.com/devsy-org/devsy/internal/devcontainer/build"
	"github.com/devsy-org/devsy/internal/devcontainer/buildkit"
	"github.com/devsy-org/devsy/internal/devcontainer/feature"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
)

func (d *dockerDriver) BuildDevContainer(
	ctx context.Context,
	req driver.BuildRequest,
) (*config.BuildInfo, error) {
	imageName := build.GetImageName(req.LocalWorkspaceFolder, req.PrebuildHash)
	if req.Options.ImageName != "" {
		imageName = req.Options.ImageName
	}
	orchestrator := &buildOrchestrator{
		driver:   d,
		resolver: &imageResolver{driver: d},
	}

	if buildInfo, found := orchestrator.resolver.tryResolve(ctx, resolveRequest{
		imageName:         imageName,
		options:           req.Options,
		extendedBuildInfo: req.ExtendedBuildInfo,
		prebuildHash:      req.PrebuildHash,
	}); found {
		return buildInfo, nil
	}

	if req.Options.NoBuild {
		return nil, fmt.Errorf("cannot build in no-build mode when the image does not exist")
	}

	buildOptions, err := d.prepareBuildOptions(req, imageName)
	if err != nil {
		return nil, err
	}

	strategy := orchestrator.selectStrategy(req.Options)
	if err := d.executeBuild(ctx, strategy, req, buildOptions); err != nil {
		return nil, err
	}

	return d.createBuildInfo(ctx, imageName, req, buildOptions)
}

// buildStrategy defines the interface for different build implementations.
type buildStrategy interface {
	build(ctx context.Context, writer io.Writer, platform string, options *build.BuildOptions) error
	name() string
}

// buildStreams are the sinks a build writes to. Combined is for producers that
// already merge stdout and stderr.
type buildStreams struct {
	stdout, stderr, combined io.Writer
}

// streamedStrategy is implemented by strategies that keep their streams apart.
type streamedStrategy interface {
	buildStreamed(
		ctx context.Context,
		streams buildStreams,
		platform string,
		options *build.BuildOptions,
	) error
	stepKey() string
}

// dockerBuildxStrategy uses docker buildx build.
type dockerBuildxStrategy struct {
	driver *dockerDriver
}

func (s *dockerBuildxStrategy) build(
	ctx context.Context,
	writer io.Writer,
	platform string,
	options *build.BuildOptions,
) error {
	return s.buildStreamed(
		ctx,
		buildStreams{stdout: writer, stderr: writer, combined: writer},
		platform,
		options,
	)
}

func (s *dockerBuildxStrategy) stepKey() string { return "docker-buildx" }

func (s *dockerBuildxStrategy) buildStreamed(
	ctx context.Context,
	streams buildStreams,
	platform string,
	options *build.BuildOptions,
) error {
	runtime := s.driver.Docker.GetRuntime()
	args := buildDockerBuildxArgs(options, platform, runtime)
	secretEnv, secretArgs, err := buildxSecretArgs(options.BuildSecrets)
	if err != nil {
		return err
	}
	args = append(args, secretArgs...)
	log.Debugf("running docker buildx build with args: %s", driver.RedactArgs(args))
	stderrBuf := &tailBuffer{limit: maxStderrDiagnostics}
	multiWriter := io.MultiWriter(streams.stderr, stderrBuf)
	if err := s.driver.Docker.RunWithEnv(
		ctx,
		secretEnv,
		args,
		docker.Streams{Stdout: streams.stdout, Stderr: multiWriter},
	); err != nil {
		if stderrBuf.Len() > 0 {
			return fmt.Errorf(
				"failed to build image: %w: %s",
				err,
				strings.TrimSpace(stderrBuf.String()),
			)
		}
		return fmt.Errorf("failed to build image: %w", err)
	}
	return nil
}

func (s *dockerBuildxStrategy) name() string {
	return "docker buildx build"
}

const maxStderrDiagnostics = 64 * 1024

// tailBuffer retains at most the last limit bytes written, so a runaway build
// log cannot grow the error message without bound while still keeping buildx's
// final diagnostic (emitted last). The full stream still reaches the writer.
type tailBuffer struct {
	buf   []byte
	limit int
}

func (c *tailBuffer) Write(p []byte) (int, error) {
	if len(p) >= c.limit {
		c.buf = append(c.buf[:0], p[len(p)-c.limit:]...)
		return len(p), nil
	}
	if len(c.buf)+len(p) > c.limit {
		c.buf = c.buf[len(c.buf)+len(p)-c.limit:]
	}
	c.buf = append(c.buf, p...)
	return len(p), nil
}

func (c *tailBuffer) Len() int       { return len(c.buf) }
func (c *tailBuffer) String() string { return string(c.buf) }

func buildDockerBuildxArgs(
	options *build.BuildOptions,
	platform string,
	runtime docker.ContainerRuntime,
) []string {
	args := []string{"buildx", "build", "-f", options.Dockerfile}
	args = appendBuildFlags(args, options.Load, options.Push)
	if options.NoCache {
		args = append(args, "--no-cache")
	}
	if options.Pull {
		args = append(args, "--pull")
	}
	args = appendImageTags(args, options.Images)
	args = appendBuildArgsAndContexts(args, options.BuildArgs, options.Contexts)
	args = appendLabels(args, options.Labels, runtime)
	args = appendTargetAndPlatform(args, options.Target, platform)
	args = appendCacheOptions(args, options.CacheFrom, options.CacheTo)
	args = append(args, options.CliOpts...)
	args = append(args, options.Context)
	return args
}

// buildxSecretArgs passes secrets via env references so values stay out of the argv.
func buildxSecretArgs(buildSecrets []string) (env, args []string, err error) {
	for i, entry := range buildSecrets {
		name, value, err := buildkit.SplitBuildSecret(i, entry)
		if err != nil {
			return nil, nil, err
		}
		envVar := "DEVSY_BUILD_SECRET_" + name
		env = append(env, envVar+"="+value)
		args = append(args, "--secret", "id="+name+",env="+envVar)
	}

	return env, args, nil
}

func appendBuildFlags(args []string, load, push bool) []string {
	if load {
		args = append(args, "--load")
	}
	if push {
		args = append(args, "--push")
	}
	return args
}

func appendImageTags(args []string, images []string) []string {
	for _, image := range images {
		args = append(args, "-t", image)
	}
	return args
}

func appendBuildArgsAndContexts(args []string, buildArgs, contexts map[string]string) []string {
	// Sort keys for deterministic output
	buildArgKeys := make([]string, 0, len(buildArgs))
	for k := range buildArgs {
		buildArgKeys = append(buildArgKeys, k)
	}
	sort.Strings(buildArgKeys)

	for _, k := range buildArgKeys {
		args = append(args, "--build-arg", k+"="+buildArgs[k])
	}

	contextKeys := make([]string, 0, len(contexts))
	for k := range contexts {
		contextKeys = append(contextKeys, k)
	}
	sort.Strings(contextKeys)

	for _, k := range contextKeys {
		args = append(args, "--build-context", k+"="+contexts[k])
	}
	return args
}

func appendLabels(
	args []string,
	labels map[string]string,
	runtime docker.ContainerRuntime,
) []string {
	keys := make([]string, 0, len(labels))
	for k := range labels {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, k := range keys {
		value := runtime.EncodeBuildLabelValue(labels[k])
		args = append(args, "--label", k+"="+value)
	}
	return args
}

func appendTargetAndPlatform(args []string, target, platform string) []string {
	if target != "" {
		args = append(args, "--target", target)
	}
	if platform != "" {
		args = append(args, "--platform", platform)
	}
	return args
}

func appendCacheOptions(args []string, cacheFrom, cacheTo []string) []string {
	for _, cache := range cacheFrom {
		args = append(args, "--cache-from", cache)
	}
	for _, cache := range cacheTo {
		args = append(args, "--cache-to", cache)
	}
	return args
}

// buildkitStrategy implements buildkit-based builds.
type buildkitStrategy struct {
	driver *dockerDriver
}

func (s *buildkitStrategy) build(
	ctx context.Context,
	writer io.Writer,
	platform string,
	options *build.BuildOptions,
) error {
	return s.buildStreamed(
		ctx,
		buildStreams{stdout: writer, stderr: writer, combined: writer},
		platform,
		options,
	)
}

func (s *buildkitStrategy) stepKey() string { return "buildkit" }

func (s *buildkitStrategy) buildStreamed(
	ctx context.Context,
	streams buildStreams,
	platform string,
	options *build.BuildOptions,
) error {
	dockerClient, err := s.newDockerClient(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = dockerClient.Close() }()

	buildKitClient, err := buildkit.NewDockerClient(ctx, dockerClient)
	if err != nil {
		return fmt.Errorf("create buildkit client: %w", err)
	}
	defer func() { _ = buildKitClient.Close() }()

	if err := buildkit.Build(ctx, buildKitClient, buildkit.BuildRequest{
		Writer:   streams.combined,
		Platform: platform,
		Options:  options,
	}); err != nil {
		return fmt.Errorf("build: %w", err)
	}
	return nil
}

// Podman and nerdctl keep the process-environment client. Elevated Docker also
// does, but only when the provider does not retarget the daemon: dial-stdio
// cannot run elevated, and silently using the process daemon would build on the
// wrong host.
func (s *buildkitStrategy) newDockerClient(ctx context.Context) (*docker.Client, error) {
	helper := s.driver.Docker
	if err := rejectElevatedDaemonOverrides(helper); err != nil {
		return nil, err
	}
	if helper.Elevator != nil || helper.IsPodman() || helper.IsNerdctl() {
		client, err := docker.NewClient(ctx)
		if err != nil {
			return nil, fmt.Errorf("create docker client: %w", err)
		}
		return client, nil
	}

	invocation, err := docker.NewDockerInvocation(helper)
	if err != nil {
		return nil, fmt.Errorf("capture docker invocation: %w", err)
	}
	client, err := docker.NewClientWithInvocation(ctx, invocation)
	if err != nil {
		return nil, fmt.Errorf("create docker client: %w", err)
	}
	return client, nil
}

func rejectElevatedDaemonOverrides(helper *docker.DockerHelper) error {
	if helper.Elevator == nil || helper.IsPodman() || helper.IsNerdctl() {
		return nil
	}
	keys := docker.ProviderDaemonOverrides(helper)
	if len(keys) == 0 {
		return nil
	}
	return fmt.Errorf(
		"internal BuildKit is unsupported with privilege elevation when the provider "+
			"overrides %s; remove the elevation or the override, or use the "+
			"docker buildx builder",
		strings.Join(keys, ", "),
	)
}

func (s *buildkitStrategy) name() string {
	return "internal buildkit"
}

// imageResolver attempts to resolve an existing image.
type imageResolver struct {
	driver *dockerDriver
}

type resolveRequest struct {
	imageName         string
	options           provider.BuildOptions
	extendedBuildInfo *feature.ExtendedBuildInfo
	prebuildHash      string
}

func (r *imageResolver) tryResolve(
	ctx context.Context,
	req resolveRequest,
) (*config.BuildInfo, bool) {
	if req.options.Repository != "" || req.options.ForceBuild {
		return nil, false
	}

	imageDetails, err := r.driver.Docker.InspectImage(ctx, req.imageName, false)
	if err != nil {
		if errors.Is(err, docker.ErrImageNotFound) {
			log.Debugf("no local image %s; building from source", req.imageName)
		} else {
			log.Warnf(
				"could not inspect local image %s, building from source: %v",
				req.imageName, err,
			)
		}
		return nil, false
	}

	if imageDetails == nil {
		return nil, false
	}

	log.Debugf("found existing local image %s", req.imageName)
	buildkit.RecordSkipped(ctx, "image", "image_reused")
	return &config.BuildInfo{
		ImageDetails:  imageDetails,
		ImageMetadata: req.extendedBuildInfo.MetadataConfig,
		ImageName:     req.imageName,
		PrebuildHash:  req.prebuildHash,
		RegistryCache: req.options.RegistryCache,
		Tags:          req.options.Tag,
		BuiltLocally:  true,
	}, true
}

// buildOrchestrator coordinates the build process.
type buildOrchestrator struct {
	driver   *dockerDriver
	resolver *imageResolver
}

func (o *buildOrchestrator) selectStrategy(options provider.BuildOptions) buildStrategy {
	if o.driver.Docker.IsWSLC() {
		return &wslcBuildStrategy{driver: o.driver}
	}

	if !o.driver.Docker.GetRuntime().SupportsInternalBuildKit() {
		log.Debugf(
			"%s detected, forcing docker buildx strategy",
			o.driver.Docker.GetRuntime().Name(),
		)
		return &dockerBuildxStrategy{driver: o.driver}
	}

	builder := o.driver.Docker.Builder

	// Select docker buildx if configured and not forcing internal buildkit
	if (builder == docker.DockerBuilderDefault || builder == docker.DockerBuilderBuildX) &&
		!options.ForceInternalBuildKit && o.buildxExists(context.Background()) {
		return &dockerBuildxStrategy{driver: o.driver}
	}

	// Otherwise use internal buildkit
	return &buildkitStrategy{driver: o.driver}
}

func (o *buildOrchestrator) buildxExists(ctx context.Context) bool {
	buf := &bytes.Buffer{}
	err := o.driver.Docker.Run(
		ctx,
		[]string{"buildx", "version"},
		docker.Streams{Stdout: buf, Stderr: buf},
	)
	return err == nil
}

func (d *dockerDriver) prepareBuildOptions(
	req driver.BuildRequest,
	imageName string,
) (*build.BuildOptions, error) {
	buildOptions, err := build.NewOptions(build.NewOptionsParams{
		DockerfilePath:    req.DockerfilePath,
		DockerfileContent: req.DockerfileContent,
		ParsedConfig:      req.ParsedConfig,
		ExtendedBuildInfo: req.ExtendedBuildInfo,
		ImageName:         imageName,
		Options:           req.Options,
		PrebuildHash:      req.PrebuildHash,
	})
	if err != nil {
		return nil, err
	}

	log.Debugf("prepared build options: %+v", redactBuildSecrets(buildOptions))
	return buildOptions, nil
}

func redactBuildSecrets(buildOptions *build.BuildOptions) build.BuildOptions {
	redacted := *buildOptions
	redacted.CliOpts = driver.RedactedArgs(buildOptions.CliOpts)
	redacted.BuildArgs = make(map[string]string, len(buildOptions.BuildArgs))
	for name := range buildOptions.BuildArgs {
		redacted.BuildArgs[name] = "****"
	}
	if len(buildOptions.BuildSecrets) == 0 {
		return redacted
	}
	names := make([]string, len(buildOptions.BuildSecrets))
	for i, entry := range buildOptions.BuildSecrets {
		name, _, _ := strings.Cut(entry, "=")
		names[i] = name + "=<redacted>"
	}
	redacted.BuildSecrets = names
	return redacted
}

func (d *dockerDriver) executeBuild(
	ctx context.Context,
	strategy buildStrategy,
	req driver.BuildRequest,
	buildOptions *build.BuildOptions,
) error {
	log.Debugf("build with %s", strategy.name())
	writer := log.NewJSONLogStreamer(log.StreamerOptions{
		FallbackLevel: log.LevelInfo,
	})
	defer func() { _ = writer.Close() }()

	err := runStrategy(ctx, strategyRun{
		strategy: strategy, writer: writer, platform: req.Options.Platform, options: buildOptions,
	})
	if err != nil {
		return fmt.Errorf("%s build: %w", strategy.name(), err)
	}
	return nil
}

type strategyRun struct {
	strategy buildStrategy
	writer   io.Writer
	platform string
	options  *build.BuildOptions
}

// runStrategy tees build output to the recorded run before the logger filters
// it. Without a recorder the strategy writes to the logger only.
func runStrategy(ctx context.Context, run strategyRun) error {
	streamed, ok := run.strategy.(streamedStrategy)
	if !ok {
		return run.strategy.build(ctx, run.writer, run.platform, run.options)
	}
	key := streamed.stepKey()
	if run.platform != "" {
		key += " " + run.platform
	}
	step := buildkit.StartStep(ctx, key, run.options.BuildSecrets...)
	err := streamed.buildStreamed(ctx, buildStreams{
		stdout:   step.Tee(run.writer, workspacelogs.StreamStdout),
		stderr:   step.Tee(run.writer, workspacelogs.StreamStderr),
		combined: step.Tee(run.writer, workspacelogs.StreamCombined),
	}, run.platform, run.options)
	step.Finish(ctx, err)

	return err
}

// createBuildInfo constructs the BuildInfo after a successful build. When pushing,
// the image may not be available locally, so ImageDetails may be nil.
func (d *dockerDriver) createBuildInfo(
	ctx context.Context,
	imageName string,
	req driver.BuildRequest,
	buildOptions *build.BuildOptions,
) (*config.BuildInfo, error) {
	var imageDetails *config.ImageDetails
	if !buildOptions.Push {
		var err error
		imageDetails, err = d.Docker.InspectImage(ctx, imageName, false)
		if err != nil {
			return nil, fmt.Errorf("get image details: %w", err)
		}
	}

	return &config.BuildInfo{
		ImageDetails:  imageDetails,
		ImageMetadata: req.ExtendedBuildInfo.MetadataConfig,
		ImageName:     imageName,
		PrebuildHash:  req.PrebuildHash,
		RegistryCache: req.Options.RegistryCache,
		Tags:          req.Options.Tag,
		BuiltLocally:  !buildOptions.Push,
	}, nil
}
