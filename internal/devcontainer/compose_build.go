package devcontainer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/devsy-org/devsy/internal/compose"
	"github.com/devsy-org/devsy/internal/devcontainer/build"
	"github.com/devsy-org/devsy/internal/devcontainer/buildkit"
	"github.com/devsy-org/devsy/internal/devcontainer/feature"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/dockerfile"
	"github.com/devsy-org/devsy/internal/workspacelogs"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/google/go-containerregistry/pkg/name"
	"gopkg.in/yaml.v3"
)

// featureFolderCopyPattern matches COPY/ADD directives that reference the
// devsy feature folder so they can be rewritten to a path relative to a custom
// build context. Compiled once because the folder name is a build-time constant.
var featureFolderCopyPattern = regexp.MustCompile(
	`(COPY|ADD)(\s+)\./` + regexp.QuoteMeta(config.DevsyContextFeatureFolder) + `/`,
)

const composeDefaultPlatformEnv = "DOCKER_DEFAULT_PLATFORM"

// prepareComposeBuildInfo modifies a compose project's devcontainer Dockerfile
// to ensure it can be extended with features. If an Image is specified instead
// of a Build, the metadata from the Image is used to populate the build info.
// composeBuildSource is the compose service to build, the stage to build to, and
// the image the service resolved to.
type composeBuildSource struct {
	service     *composetypes.ServiceConfig
	buildTarget string
	resolved    *config.ImageDetails
}

func (r *runner) prepareComposeBuildInfo(
	ctx context.Context,
	subCtx *config.SubstitutionContext,
	src composeBuildSource,
) (composeBuildInfo, error) {
	composeService, buildTarget, resolvedImage := src.service, src.buildTarget, src.resolved
	if composeService.Build == nil {
		imageBuildInfo, err := imageBuildInfoFromDetails(subCtx, resolvedImage)
		if err != nil {
			return composeBuildInfo{}, err
		}
		return composeBuildInfo{imageBuildInfo: imageBuildInfo, buildTarget: buildTarget}, nil
	}

	return r.prepareComposeDockerfileBuildInfo(ctx, subCtx, composeService)
}

func composeDockerfilePath(service *composetypes.ServiceConfig) string {
	if service.Build == nil {
		return ""
	}
	filename := service.Build.Dockerfile
	if path.IsAbs(filename) {
		return filename
	}
	return filepath.Join(service.Build.Context, filename)
}

// prepareComposeDockerfileBuildInfo handles the Build-backed branch of
// prepareComposeBuildInfo: it reads the service Dockerfile, resolves the build
// target (ensuring a final stage name for multi-stage builds), and extracts the
// image build info.
func (r *runner) prepareComposeDockerfileBuildInfo(
	ctx context.Context,
	subCtx *config.SubstitutionContext,
	composeService *composetypes.ServiceConfig,
) (composeBuildInfo, error) {
	dockerFilePath := composeDockerfilePath(composeService)

	// #nosec G304 -- dockerFilePath is derived from trusted devcontainer config.
	originalDockerfile, err := os.ReadFile(dockerFilePath)
	if err != nil {
		return composeBuildInfo{}, err
	}

	// Determine build target. If a multi stage build is used, ensure it is
	// valid and modify the Dockerfile if necessary.
	originalTarget := composeService.Build.Target
	buildTarget, dockerfileContents, err := resolveComposeBuildTarget(
		originalTarget,
		originalDockerfile,
	)
	if err != nil {
		return composeBuildInfo{}, err
	}

	imageBuildInfo, err := r.getImageBuildInfoFromDockerfile(
		// The caller's context owns this build operation; preserve cancellation
		// through Dockerfile base-image inspection.
		ctx,
		subCtx,
		dockerfileInput{
			content:   string(originalDockerfile),
			buildArgs: mappingToMap(composeService.Build.Args),
			target:    originalTarget,
		},
	)
	if err != nil {
		return composeBuildInfo{}, err
	}

	return composeBuildInfo{
		imageBuildInfo:     imageBuildInfo,
		dockerfileContents: dockerfileContents,
		buildTarget:        buildTarget,
	}, nil
}

func resolveComposeBuildTarget(
	originalTarget string,
	originalDockerfile []byte,
) (buildTarget, dockerfileContents string, err error) {
	if originalTarget != "" {
		// Preserve the Dockerfile so a build-backed service is not misclassified as image-based.
		return originalTarget, string(originalDockerfile), nil
	}

	contents := string(originalDockerfile)
	lastStageName, modifiedDockerfile, err := dockerfile.EnsureFinalStageName(
		contents,
		config.DockerfileDefaultTarget,
	)
	if err != nil {
		return "", "", err
	}
	if modifiedDockerfile != "" {
		return lastStageName, modifiedDockerfile, nil
	}
	return lastStageName, contents, nil
}

// This extends the build information for docker compose containers.
func (r *runner) buildAndExtendDockerCompose(
	ctx context.Context,
	params *buildAndExtendParams,
) (composeExtendResult, error) {
	if r.workspaceConfig != nil && len(r.workspaceConfig.CLIOptions.BuildSecrets) > 0 {
		return composeExtendResult{}, fmt.Errorf(
			"build secrets require the BuildKit builder and are not supported for docker compose builds",
		)
	}

	prepared, err := r.prepareExtendedComposeBuild(ctx, params)
	if err != nil {
		return composeExtendResult{}, err
	}

	target, err := r.resolveComposeBuildTarget(prepared, params)
	defer target.cleanup()
	if err != nil {
		return composeExtendResult{buildImageName: target.buildImageName}, err
	}

	if err := r.runComposeExtendedBuild(ctx, params, target.dockerComposeFilePath); err != nil {
		return composeExtendResult{buildImageName: target.buildImageName}, err
	}

	result := composeExtendResult{
		buildImageName:       target.buildImageName,
		composeBuildFilePath: target.dockerComposeFilePath,
		imageMetadata:        prepared.extendImageBuildInfo.MetadataConfig,
	}
	if params.composeService.Build == nil && !hasFeatureBuildInfo(prepared.extendImageBuildInfo) {
		// Image-only services retain the same resolved image through metadata
		// planning and runtime pinning, even if another operation moves the tag.
		result.imageDetails = prepared.imageBuildInfo.ImageDetails
	}
	return result, nil
}

// composeBuildTarget holds the resolved image name, override compose file
// path (if any), and cleanup for the feature override compose file.
type composeBuildTarget struct {
	buildImageName        string
	dockerComposeFilePath string
	cleanup               func()
}

// resolveComposeBuildTarget determines the image name to build and, when the
// build has features, writes the feature override compose file to build
// against. The returned cleanup func is always non-nil and safe to defer.
func (r *runner) resolveComposeBuildTarget(
	prepared preparedComposeBuild,
	params *buildAndExtendParams,
) (composeBuildTarget, error) {
	target := composeBuildTarget{cleanup: func() {}}

	buildImageName, err := composeBuildImageName(
		params.composeHelper,
		params.project.Name,
		params.composeService,
		hasFeatureBuildInfo(prepared.extendImageBuildInfo),
	)
	target.buildImageName = buildImageName
	if err != nil {
		return target, err
	}

	target.dockerComposeFilePath, target.cleanup, err = r.composeFeatureOverride(
		prepared,
		params.composeService,
		buildImageName,
	)
	return target, err
}

// runComposeExtendedBuild assembles the compose build arguments and runs
// "docker compose ... build" against the (possibly feature-extended) compose
// override file.
func (r *runner) runComposeExtendedBuild(
	ctx context.Context,
	params *buildAndExtendParams,
	dockerComposeFilePath string,
) error {
	buildArgs := composeBuildArgs(&composeBuildArgsParams{
		projectName:             params.project.Name,
		globalArgs:              params.globalArgs,
		overrideComposeFilePath: dockerComposeFilePath,
		pull:                    params.pull,
		noCache:                 params.noCache,
		serviceName:             params.composeService.Name,
		runServices:             params.parsedConfig.Config.RunServices,
	})

	return r.runComposeBuild(ctx, params.composeHelper, buildArgs)
}

// composeFeatureOverride builds the feature override compose file when the build
// has features, returning the override path (empty when none) and a cleanup
// function that is always safe to defer.
func (r *runner) composeFeatureOverride(
	prepared preparedComposeBuild,
	composeService *composetypes.ServiceConfig,
	buildImageName string,
) (string, func(), error) {
	if !hasFeatureBuildInfo(prepared.extendImageBuildInfo) {
		return "", func() {}, nil
	}
	return r.writeFeatureBuildOverride(&featureBuildOverrideParams{
		extendImageBuildInfo: prepared.extendImageBuildInfo,
		composeService:       composeService,
		buildImageName:       buildImageName,
		dockerfileContents:   prepared.dockerfileContents,
		buildTarget:          prepared.buildTarget,
	})
}

// preparedComposeBuild holds the resolved base build info and feature-extended
// build info used to assemble the compose build.
type preparedComposeBuild struct {
	imageBuildInfo       *config.ImageBuildInfo
	extendImageBuildInfo *feature.ExtendedBuildInfo
	dockerfileContents   string
	buildTarget          string
}

// prepareExtendedComposeBuild resolves the base image build info for the compose
// service and computes the feature-extended build info on top of it.
func (r *runner) prepareExtendedComposeBuild(
	ctx context.Context,
	params *buildAndExtendParams,
) (preparedComposeBuild, error) {
	const defaultBuildTarget = "dev_container_auto_added_stage_label"
	var resolvedImage *config.ImageDetails
	if params.composeService.Build == nil {
		var err error
		resolvedImage, err = prepareComposeServiceImage(ctx, params)
		if err != nil {
			return preparedComposeBuild{}, err
		}
	}

	buildInfo, err := r.prepareComposeBuildInfo(ctx, params.substitutionContext, composeBuildSource{
		service:     params.composeService,
		buildTarget: defaultBuildTarget,
		resolved:    resolvedImage,
	})
	if err != nil {
		return preparedComposeBuild{}, err
	}

	extendImageBuildInfo, err := feature.GetExtendedBuildInfo(&feature.ExtendedBuildParams{
		ExecutionContext:   ctx,
		Ctx:                params.substitutionContext,
		ImageBuildInfo:     buildInfo.imageBuildInfo,
		Target:             buildInfo.buildTarget,
		DevContainerConfig: params.parsedConfig,
		ForceBuild:         false,
		SecretOpts: &feature.SecretOptions{
			SecretsFile: params.featureSecretsFile,
			Prompter:    &feature.TerminalSecretPrompter{},
		},
		FrozenLockfile: params.frozenLockfile,
		NoLockfile:     params.noLockfile,
	})
	if err != nil {
		return preparedComposeBuild{}, err
	}

	return preparedComposeBuild{
		imageBuildInfo:       buildInfo.imageBuildInfo,
		extendImageBuildInfo: extendImageBuildInfo,
		dockerfileContents:   buildInfo.dockerfileContents,
		buildTarget:          buildInfo.buildTarget,
	}, nil
}

// Resolve image-backed services locally before reading their metadata so the
// creation plan describes the runtime's platform and immutable image identity.
func prepareComposeServiceImage(
	ctx context.Context,
	params *buildAndExtendParams,
) (*config.ImageDetails, error) {
	service := params.composeService
	helper := params.composeHelper.Docker
	platform := composeServicePlatform(service, helper.Environment)
	details, inspectErr := helper.InspectImageForPlatform(ctx, service.Image, platform)
	if inspectErr != nil && !errors.Is(inspectErr, docker.ErrImageNotFound) {
		return nil, inspectErr
	}
	pull, err := composeServiceImageNeedsPull(params, details, time.Now())
	if err != nil {
		return nil, err
	}
	if !pull {
		return details, inspectErr
	}
	writer := log.Writer(log.LevelInfo)
	defer func() { _ = writer.Close() }()
	if err := helper.Pull(ctx, docker.PullOptions{
		Image: service.Image, Platform: platform, Stdout: writer, Stderr: writer,
	}); err != nil {
		return nil, fmt.Errorf("pull compose service image: %w", err)
	}
	return helper.InspectImageForPlatform(ctx, service.Image, platform)
}

func composeServicePlatform(service *composetypes.ServiceConfig, environment []string) string {
	if service.Platform != "" {
		return service.Platform
	}
	platform := os.Getenv(composeDefaultPlatformEnv)
	for _, entry := range environment {
		key, value, _ := strings.Cut(entry, "=")
		if key == composeDefaultPlatformEnv {
			platform = value
		}
	}
	return platform
}

func composeServiceImageNeedsPull(
	params *buildAndExtendParams,
	details *config.ImageDetails,
	now time.Time,
) (bool, error) {
	service := params.composeService
	if len(params.parsedConfig.Config.Features) == 0 {
		return composeImageNeedsPull(service, details, now)
	}
	// Feature extension turns this image into a Dockerfile FROM input. --pull
	// refreshes it independently of the final service's pull policy. Otherwise,
	// absent an explicit policy, preserve the build's local-cache default,
	// including locally tagged latest images that have no registry counterpart.
	if params.pull {
		return true, nil
	}
	if service.PullPolicy == "" {
		return details == nil, nil
	}
	return composeImageNeedsPull(service, details, now)
}

func composeImageNeedsPull(
	service *composetypes.ServiceConfig,
	details *config.ImageDetails,
	now time.Time,
) (bool, error) {
	policy, interval, err := service.GetPullPolicy()
	if err != nil {
		return false, err
	}
	switch policy {
	case composetypes.PullPolicyNever, composetypes.PullPolicyBuild:
		return false, nil
	case composetypes.PullPolicyAlways:
		return true, nil
	case composetypes.PullPolicyRefresh:
		if details == nil || details.Metadata == nil {
			return true, nil
		}
		return now.After(details.Metadata.LastTagTime.Add(interval)), nil
	default:
		return missingOrLatestComposeImage(service.Image, details)
	}
}

func missingOrLatestComposeImage(image string, details *config.ImageDetails) (bool, error) {
	if details == nil {
		return true, nil
	}
	ref, err := name.ParseReference(image)
	return err == nil && ref.Identifier() == "latest", err
}

// hasFeatureBuildInfo reports whether the extended build info carries a feature
// build that requires generating an override Dockerfile and compose file.
func hasFeatureBuildInfo(extendImageBuildInfo *feature.ExtendedBuildInfo) bool {
	return extendImageBuildInfo != nil && extendImageBuildInfo.FeaturesBuildInfo != nil
}

// runComposeBuild runs "docker compose ... build" with the given arguments,
// streaming output to the info log.
func (r *runner) runComposeBuild(
	ctx context.Context,
	composeHelper *compose.ComposeHelper,
	buildArgs []string,
) error {
	logWriter := log.Writer(log.LevelInfo)
	step := buildkit.StartStep(ctx, "compose")
	writer := step.Tee(io.Discard, workspacelogs.StreamCombined)
	log.Debugf("Run %s %s", composeHelper.Command, driver.RedactArgs(buildArgs))
	err := composeHelper.RunWithOutput(ctx, buildArgs,
		docker.Streams{Stdout: logWriter, Stderr: logWriter},
		compose.Output{Capture: writer, Close: logWriter.Close})
	step.Finish(ctx, err)
	return err
}

// featureBuildOverrideParams groups the inputs for writing the extended
// Dockerfile and compose build override used when features are present.
type featureBuildOverrideParams struct {
	extendImageBuildInfo *feature.ExtendedBuildInfo
	composeService       *composetypes.ServiceConfig
	buildImageName       string
	dockerfileContents   string
	buildTarget          string
}

// writeFeatureBuildOverride writes the extended Dockerfile and the compose build
// override file referencing it. It returns the override compose file path and a
// cleanup function that removes the temporary extended Dockerfile directory. The
// cleanup function is always non-nil and safe to defer even on error.
func (r *runner) writeFeatureBuildOverride(
	params *featureBuildOverrideParams,
) (composeFilePath string, cleanup func(), err error) {
	cleanup = func() {}

	dockerfileContents := params.dockerfileContents
	// If the dockerfile is empty (because an Image was used), reference that
	// image as the build target after the features / modified contents.
	if dockerfileContents == "" {
		if params.composeService.Image == "" && params.composeService.Build == nil {
			return "", cleanup, fmt.Errorf(
				"compose service %q has no image or build configuration",
				params.composeService.Name,
			)
		}
		sanitizedImage := strings.ReplaceAll(
			strings.ReplaceAll(params.composeService.Image, "\n", ""),
			"\r",
			"",
		)
		dockerfileContents = fmt.Sprintf("FROM %s AS %s\n", sanitizedImage, params.buildTarget)
	}

	// The feature build info rewrites the Dockerfile path, so the original path
	// is intentionally empty here.
	extendedDockerfilePath, extendedDockerfileContent := r.extendedDockerfile(
		params.extendImageBuildInfo.FeaturesBuildInfo,
		"",
		dockerfileContents,
	)

	log.Debugf(
		"Creating extended Dockerfile %s with content: \n %s",
		extendedDockerfilePath,
		extendedDockerfileContent,
	)

	cleanup = func() { _ = os.RemoveAll(filepath.Dir(extendedDockerfilePath)) }

	composeFilePath, err = r.extendedDockerComposeBuild(&extendedComposeBuildParams{
		composeService:    params.composeService,
		buildImageName:    params.buildImageName,
		dockerFilePath:    extendedDockerfilePath,
		dockerfileContent: extendedDockerfileContent,
		featuresBuildInfo: params.extendImageBuildInfo.FeaturesBuildInfo,
	})
	if err != nil {
		return "", cleanup, err
	}

	return composeFilePath, cleanup, nil
}

// composeBuildArgsParams groups the inputs for assembling compose build args.
type composeBuildArgsParams struct {
	projectName             string
	globalArgs              []string
	overrideComposeFilePath string
	pull                    bool
	noCache                 bool
	serviceName             string
	runServices             []string
}

// composeBuildArgs assembles the "docker compose ... build" argument list,
// adding the override file, --pull/--no-cache build modifiers, and any
// explicitly requested run services.
func composeBuildArgs(params *composeBuildArgsParams) []string {
	buildArgs := []string{composeProjectNameFlag, params.projectName}
	buildArgs = append(buildArgs, params.globalArgs...)
	if params.overrideComposeFilePath != "" {
		buildArgs = append(buildArgs, "-f", params.overrideComposeFilePath)
	}
	buildArgs = append(buildArgs, "build")
	if params.pull {
		buildArgs = append(buildArgs, "--pull")
	}
	if params.noCache {
		buildArgs = append(buildArgs, "--no-cache")
	}

	// Only run the services defined in .devcontainer.json runServices
	if len(params.runServices) > 0 {
		buildArgs = append(buildArgs, params.serviceName)
		for _, service := range params.runServices {
			if service == params.serviceName {
				continue
			}
			buildArgs = append(buildArgs, service)
		}
	}
	return buildArgs
}

func (r *runner) extendedDockerfile(
	featureBuildInfo *feature.BuildInfo,
	dockerfilePath, dockerfileContent string,
) (string, string) {
	// extra args?
	finalDockerfilePath := dockerfilePath
	finalDockerfileContent := dockerfileContent

	// get extended build info
	if featureBuildInfo != nil {
		// rewrite dockerfile path
		finalDockerfilePath = filepath.Join(
			featureBuildInfo.FeaturesFolder,
			"Dockerfile-with-features",
		)

		// rewrite dockerfile
		finalDockerfileContent = dockerfile.RemoveSyntaxVersion(dockerfileContent)
		finalDockerfileContent = strings.TrimSpace(strings.Join([]string{
			featureBuildInfo.DockerfilePrefixContent,
			strings.TrimSpace(finalDockerfileContent),
			featureBuildInfo.DockerfileContent,
		}, "\n"))
	}

	return finalDockerfilePath, finalDockerfileContent
}

func (r *runner) setBuildPathsForContext(
	originalContext, dockerFilePath, dockerfileContent, featuresFolder string,
) (relDockerfilePath string, modifiedDockerfileContent string, err error) {
	absBuildContext, err := filepath.Abs(originalContext)
	if err != nil {
		return "", "", err
	}

	absDockerFilePath, err := filepath.Abs(dockerFilePath)
	if err != nil {
		return "", "", err
	}
	relDockerfilePath, err = filepath.Rel(absBuildContext, absDockerFilePath)
	if err != nil {
		return "", "", err
	}

	if !filepath.IsLocal(relDockerfilePath) {
		return relDockerfilePath, dockerfileContent, nil
	}

	absFeatureFolder, err := filepath.Abs(featuresFolder)
	if err != nil {
		return "", "", err
	}
	relFeaturePath, err := filepath.Rel(absBuildContext, absFeatureFolder)
	if err != nil {
		return "", "", err
	}

	// Rewrite COPY/ADD directives that reference the features folder to use the relative path
	// from the custom build context. This ensures that the features folder is referenced in the
	// Dockerfile.
	modifiedDockerfileContent = featureFolderCopyPattern.ReplaceAllString(
		dockerfileContent,
		"${1}${2}./"+filepath.ToSlash(relFeaturePath)+"/",
	)

	return relDockerfilePath, modifiedDockerfileContent, nil
}

type buildContextResult struct {
	context                 string
	dockerfilePathInContext string
	dockerfileContent       string
}

// extendedComposeBuildParams groups the inputs for writing the extended compose
// build file referencing a feature-augmented Dockerfile.
type extendedComposeBuildParams struct {
	composeService    *composetypes.ServiceConfig
	buildImageName    string
	dockerFilePath    string
	dockerfileContent string
	featuresBuildInfo *feature.BuildInfo
}

func (r *runner) extendedDockerComposeBuild(params *extendedComposeBuildParams) (string, error) {
	result, err := r.prepareBuildContext(
		params.composeService,
		params.dockerFilePath,
		params.dockerfileContent,
		params.featuresBuildInfo,
	)
	if err != nil {
		return "", err
	}

	service := r.createComposeService(&composeServiceParams{
		composeService:          params.composeService,
		buildImageName:          params.buildImageName,
		dockerfilePathInContext: result.dockerfilePathInContext,
		buildContext:            result.context,
		featuresBuildInfo:       params.featuresBuildInfo,
	})
	if !filepath.IsLocal(result.dockerfilePathInContext) {
		if err := result.addFeatureSource(service.Build, params.featuresBuildInfo); err != nil {
			return "", err
		}
	}
	if err := os.WriteFile(
		params.dockerFilePath,
		[]byte(result.dockerfileContent),
		0o600,
	); err != nil {
		return "", err
	}
	if err := build.StageDockerfileIgnore(
		composeDockerfilePath(params.composeService),
		params.dockerFilePath,
		result.dockerfilePathInContext,
	); err != nil {
		return "", fmt.Errorf("stage Compose Dockerfile ignore rules: %w", err)
	}
	return r.writeComposeFile(service)
}

func (b *buildContextResult) addFeatureSource(
	build *composetypes.BuildConfig,
	info *feature.BuildInfo,
) error {
	const source = "COPY ./" + config.DevsyContextFeatureFolder + "/ "
	generated := strings.TrimSpace(info.DockerfileContent)
	original, ok := strings.CutSuffix(b.dockerfileContent, generated)
	if !ok || !strings.Contains(generated, source) {
		return errors.New("cannot locate the generated Compose feature copy")
	}
	sourceName := composeFeatureSourceName(build.AdditionalContexts, original)
	contexts := make(composetypes.Mapping, len(build.AdditionalContexts)+1)
	maps.Copy(contexts, build.AdditionalContexts)
	contexts[sourceName] = info.FeaturesFolder
	build.AdditionalContexts = contexts
	b.dockerfileContent = original + strings.Replace(
		generated,
		source,
		"COPY --from="+sourceName+" / ",
		1,
	)
	return nil
}

func composeFeatureSourceName(contexts composetypes.Mapping, original string) string {
	lower := strings.ToLower(original)
	candidate := "devsy-features"
	for i := 1; ; i++ {
		if _, used := contexts[candidate]; !used && !strings.Contains(lower, candidate) {
			return candidate
		}
		candidate = fmt.Sprintf("devsy-features-%d", i)
	}
}

func (r *runner) prepareBuildContext(
	composeService *composetypes.ServiceConfig,
	dockerFilePath, dockerfileContent string,
	featuresBuildInfo *feature.BuildInfo,
) (*buildContextResult, error) {
	buildContext := filepath.Dir(featuresBuildInfo.FeaturesFolder)
	relDockerFilePath, err := filepath.Rel(buildContext, dockerFilePath)
	if err != nil {
		return nil, err
	}

	result := &buildContextResult{
		context:                 buildContext,
		dockerfilePathInContext: relDockerFilePath,
		dockerfileContent:       dockerfileContent,
	}

	if composeService.Build != nil && composeService.Build.Context != "" {
		relDockerFilePath, modifiedDockerfileContent, err := r.setBuildPathsForContext(
			composeService.Build.Context,
			dockerFilePath,
			dockerfileContent,
			featuresBuildInfo.FeaturesFolder,
		)
		if err != nil {
			return nil, err
		}
		log.Debugf(
			"modified Dockerfile path in context to %s and content for extended compose build context %s",
			relDockerFilePath,
			composeService.Build.Context,
		)
		result.context = composeService.Build.Context
		result.dockerfilePathInContext = relDockerFilePath
		result.dockerfileContent = modifiedDockerfileContent
	}

	return result, nil
}

// composeServiceParams groups the inputs for building the override compose
// service definition.
type composeServiceParams struct {
	composeService          *composetypes.ServiceConfig
	buildImageName          string
	dockerfilePathInContext string
	buildContext            string
	featuresBuildInfo       *feature.BuildInfo
}

func (r *runner) createComposeService(params *composeServiceParams) *composetypes.ServiceConfig {
	composeService := params.composeService
	featuresBuildInfo := params.featuresBuildInfo

	// Clone Build instead of starting empty, so fields this function does not
	// set explicitly (Platforms, ShmSize, CacheFrom, ...) aren't dropped.
	var build composetypes.BuildConfig
	if composeService.Build != nil {
		build = *composeService.Build
	}
	build.Dockerfile = params.dockerfilePathInContext
	build.Context = params.buildContext

	service := &composetypes.ServiceConfig{
		Name:  composeService.Name,
		Build: &build,
	}
	if params.buildImageName != "" {
		service.Image = stripDigestFromImageRef(params.buildImageName)
	}

	if composeService.Build != nil && composeService.Build.Target != "" {
		service.Build.Target = featuresBuildInfo.OverrideTarget
	}

	service.Build.Args = composetypes.NewMappingWithEquals([]string{"BUILDKIT_INLINE_CACHE=1"})
	for k, v := range featuresBuildInfo.BuildArgs {
		service.Build.Args[k] = &v
	}

	// Platform and Build.Platforms are independent compose fields; fall back
	// to Platform only if the clone above didn't already set Build.Platforms.
	if composeService.Platform != "" && len(service.Build.Platforms) == 0 {
		service.Build.Platforms = composetypes.StringList{composeService.Platform}
	}

	return service
}

func composeBuildImageName(
	composeHelper *compose.ComposeHelper,
	projectName string,
	composeService *composetypes.ServiceConfig,
	hasFeatures bool,
) (string, error) {
	if hasFeatures && composeService.Image != "" && composeService.Build == nil {
		return composeHelper.GetDefaultImage(projectName, composeService.Name)
	}

	if composeService.Image != "" {
		return composeService.Image, nil
	}

	return composeHelper.GetDefaultImage(projectName, composeService.Name)
}

func (r *runner) writeComposeFile(service *composetypes.ServiceConfig) (string, error) {
	project := &composetypes.Project{
		Services: map[string]composetypes.ServiceConfig{
			service.Name: *service,
		},
	}

	dockerComposeData, err := yaml.Marshal(project)
	if err != nil {
		return "", err
	}

	dockerComposePath, err := r.writeComposeOverrideFile(
		FeaturesBuildOverrideFilePrefix,
		dockerComposeData,
	)
	if err != nil {
		return "", err
	}

	log.Debugf(
		"Creating docker-compose build %s with content:\n %s",
		dockerComposePath,
		string(dockerComposeData),
	)

	return dockerComposePath, nil
}

func stripDigestFromImageRef(imageRef string) string {
	baseRef, _, found := strings.Cut(imageRef, "@")
	if !found {
		return imageRef
	}

	return baseRef
}
