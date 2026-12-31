package devcontainer

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/devcontainer/build"
	"github.com/devsy-org/devsy/internal/devcontainer/buildkit"
	"github.com/devsy-org/devsy/internal/devcontainer/feature"
	"github.com/devsy-org/devsy/internal/devcontainer/metadata"
	"github.com/devsy-org/devsy/internal/dockerfile"
	"github.com/devsy-org/devsy/internal/image"
	"github.com/devsy-org/devsy/internal/status"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
)

func (r *runner) build(
	ctx context.Context,
	parsedConfig *config.SubstitutedConfig,
	substitutionContext *config.SubstitutionContext,
	options provider.BuildOptions,
) (*config.BuildInfo, error) {
	var buildInfo *config.BuildInfo
	var err error

	switch {
	case isDockerFileConfig(parsedConfig.Config):
		buildInfo, err = r.buildAndExtendImage(ctx, parsedConfig, substitutionContext, options)
	case isDockerComposeConfig(parsedConfig.Config):
		buildInfo, err = r.buildDevImageCompose(ctx, parsedConfig, substitutionContext, options)
	default:
		buildInfo, err = r.extendImage(ctx, parsedConfig, substitutionContext, options)
	}

	if err != nil {
		return nil, err
	}
	overlay, err := overlayForParsedConfig(ctx, parsedConfig, options.ExtraDevContainerPath)
	if err != nil {
		return nil, err
	}
	if overlay != nil {
		if buildInfo.ImageMetadata == nil {
			buildInfo.ImageMetadata = &config.ImageMetadataConfig{}
		}
		prependOverlayMetadata(overlay, buildInfo.ImageMetadata)
	}

	return buildInfo, nil
}

func (r *runner) extendImage(
	ctx context.Context,
	parsedConfig *config.SubstitutedConfig,
	substitutionContext *config.SubstitutionContext,
	options provider.BuildOptions,
) (*config.BuildInfo, error) {
	imageBase := parsedConfig.Config.Image
	imageBuildInfo, err := r.getImageBuildInfoFromImage(ctx, substitutionContext, imageBase)
	if err != nil {
		return nil, fmt.Errorf("get image build info: %w", err)
	}

	// get extend image build info
	extendedBuildInfo, err := feature.GetExtendedBuildInfo(&feature.ExtendedBuildParams{
		ExecutionContext:   ctx,
		Ctx:                substitutionContext,
		ImageBuildInfo:     imageBuildInfo,
		Target:             imageBase,
		DevContainerConfig: parsedConfig,
		ForceBuild:         options.ForceBuild,
		SecretOpts:         featureSecretOpts(options),
		FrozenLockfile:     options.FrozenLockfile,
		NoLockfile:         options.NoLockfile,
	})
	if err != nil {
		return nil, fmt.Errorf("get extended build info: %w", err)
	}

	// no need to build here
	if extendedBuildInfo == nil || extendedBuildInfo.FeaturesBuildInfo == nil {
		if hasPrebuildRepository(parsedConfig, options) {
			log.Infof("prebuild not needed: %s is used as it is, with nothing to build", imageBase)
		}
		return &config.BuildInfo{
			ImageDetails:  imageBuildInfo.ImageDetails,
			ImageMetadata: extendedBuildInfo.MetadataConfig,
			ImageName:     imageBase,
			RegistryCache: options.RegistryCache,
			Tags:          options.Tag,
			BuiltLocally:  false, // devcontainer.json "image:" reference
		}, nil
	}

	// build the image
	return r.buildImage(ctx, &buildImageParams{
		parsedConfig:        parsedConfig,
		substitutionContext: substitutionContext,
		buildInfo:           imageBuildInfo,
		extendedBuildInfo:   extendedBuildInfo,
		options:             options,
	})
}

// dockerfileBuildBase holds the resolved Dockerfile and the image base/target
// stage for a dockerfile-backed build.
type dockerfileBuildBase struct {
	path      string
	content   []byte
	imageBase string
}

// resolveDockerfileBuildBase locates and reads the Dockerfile and determines the
// image base/target stage, ensuring a final stage name when no target is set.
func (r *runner) resolveDockerfileBuildBase(
	parsedConfig *config.SubstitutedConfig,
) (*dockerfileBuildBase, error) {
	dockerFilePath, err := r.getDockerfilePath(parsedConfig.Config)
	if err != nil {
		return nil, err
	}

	// #nosec G304 -- dockerFilePath is derived from trusted devcontainer config.
	dockerFileContent, err := os.ReadFile(dockerFilePath)
	if err != nil {
		return nil, err
	}

	if target := parsedConfig.Config.GetTarget(); target != "" {
		return &dockerfileBuildBase{
			path:      dockerFilePath,
			content:   dockerFileContent,
			imageBase: target,
		}, nil
	}

	lastTargetName, modifiedDockerfileContents, err := dockerfile.EnsureFinalStageName(
		string(dockerFileContent),
		config.DockerfileDefaultTarget,
	)
	if err != nil {
		return nil, err
	}
	if modifiedDockerfileContents != "" {
		dockerFileContent = []byte(modifiedDockerfileContents)
	}

	return &dockerfileBuildBase{
		path:      dockerFilePath,
		content:   dockerFileContent,
		imageBase: lastTargetName,
	}, nil
}

func (r *runner) buildAndExtendImage(
	ctx context.Context,
	parsedConfig *config.SubstitutedConfig,
	substitutionContext *config.SubstitutionContext,
	options provider.BuildOptions,
) (*config.BuildInfo, error) {
	base, err := r.resolveDockerfileBuildBase(parsedConfig)
	if err != nil {
		return nil, err
	}

	// get image build info
	imageBuildInfo, err := r.getImageBuildInfoFromDockerfile(
		ctx,
		substitutionContext,
		dockerfileInput{
			content:   string(base.content),
			buildArgs: parsedConfig.Config.GetArgs(),
			target:    parsedConfig.Config.GetTarget(),
		},
	)
	if err != nil {
		return nil, fmt.Errorf("get image build info: %w", err)
	}

	// get extend image build info
	extendedBuildInfo, err := feature.GetExtendedBuildInfo(&feature.ExtendedBuildParams{
		ExecutionContext:   ctx,
		Ctx:                substitutionContext,
		ImageBuildInfo:     imageBuildInfo,
		Target:             base.imageBase,
		DevContainerConfig: parsedConfig,
		ForceBuild:         options.ForceBuild,
		SecretOpts:         featureSecretOpts(options),
		FrozenLockfile:     options.FrozenLockfile,
		NoLockfile:         options.NoLockfile,
	})
	if err != nil {
		return nil, fmt.Errorf("get extended build info: %w", err)
	}

	// build the image
	return r.buildImage(ctx, &buildImageParams{
		parsedConfig:        parsedConfig,
		substitutionContext: substitutionContext,
		buildInfo:           imageBuildInfo,
		extendedBuildInfo:   extendedBuildInfo,
		dockerfilePath:      base.path,
		dockerfileContent:   string(base.content),
		options:             options,
	})
}

func (r *runner) getDockerfilePath(parsedConfig *config.DevContainerConfig) (string, error) {
	if parsedConfig.Origin == "" {
		return "", fmt.Errorf(
			"config origin path is empty, cannot resolve dockerfile location without knowing " +
				"where devcontainer config was loaded from",
		)
	}

	dockerfilePathFromConfig := parsedConfig.GetDockerfile()
	var dockerfilePath string
	if filepath.IsAbs(dockerfilePathFromConfig) {
		log.Debugf(
			"using absolute dockerfile path: dockerfilePath=%s, pathType=absolute",
			dockerfilePathFromConfig,
		)
		dockerfilePath = dockerfilePathFromConfig
	} else {
		configFileDir := filepath.Dir(parsedConfig.Origin)
		dockerfilePath = filepath.Join(configFileDir, dockerfilePathFromConfig)
		log.Debugf(
			"using relative dockerfile path: dockerfilePath=%s, configDir=%s, pathType=relative",
			dockerfilePathFromConfig,
			configFileDir,
		)
	}

	log.Debugf("resolved dockerfile path: finalPath=%s", dockerfilePath)

	_, err := os.Stat(dockerfilePath)
	if err != nil {
		return "", fmt.Errorf("dockerfile not found at %s: %w", dockerfilePath, err)
	}

	return dockerfilePath, nil
}

func (r *runner) getImageBuildInfoFromImage(
	ctx context.Context,
	substitutionContext *config.SubstitutionContext,
	imageName string,
) (*config.ImageBuildInfo, error) {
	imageDetails := r.imageDetails
	var err error
	if imageDetails != nil && imageName != r.imageDetailsImage {
		return nil, fmt.Errorf("configured image details do not match selected image %q", imageName)
	}
	if imageDetails == nil {
		imageDetails, err = r.inspectImage(ctx, imageName)
		if err != nil {
			return nil, err
		}
	}
	return imageBuildInfoFromDetails(substitutionContext, imageDetails)
}

func imageBuildInfoFromDetails(
	substitutionContext *config.SubstitutionContext,
	imageDetails *config.ImageDetails,
) (*config.ImageBuildInfo, error) {
	user := "root"
	if imageDetails.Config.User != "" {
		user = imageDetails.Config.User
	}

	imageMetadata, err := metadata.GetImageMetadata(imageDetails, substitutionContext)
	if err != nil {
		return nil, fmt.Errorf("get image metadata: %w", err)
	}

	return &config.ImageBuildInfo{
		ImageDetails: imageDetails,
		User:         user,
		Metadata:     imageMetadata,
	}, nil
}

// dockerfileInput is the Dockerfile content and build settings to inspect.
type dockerfileInput struct {
	content   string
	buildArgs map[string]string
	target    string
}

func (r *runner) getImageBuildInfoFromDockerfile(
	ctx context.Context,
	substitutionContext *config.SubstitutionContext,
	input dockerfileInput,
) (*config.ImageBuildInfo, error) {
	dockerFileContent, buildArgs, target := input.content, input.buildArgs, input.target
	parsedDockerfile, err := dockerfile.Parse(dockerFileContent)
	if err != nil {
		return nil, fmt.Errorf("parse dockerfile: %w", err)
	}

	if err := validateDockerfileTarget(parsedDockerfile, target); err != nil {
		return nil, err
	}

	baseImage := parsedDockerfile.FindBaseImage(buildArgs, target)
	if baseImage == "" {
		return nil, fmt.Errorf("find base image %s", target)
	}

	imageDetails, err := r.inspectImage(ctx, baseImage)
	if err != nil {
		return nil, fmt.Errorf("inspect image %s: %w", baseImage, err)
	}

	user := resolveDockerfileUser(parsedDockerfile, buildArgs, imageDetails, target)

	// parse metadata from image details
	imageMetadataConfig, err := metadata.GetImageMetadata(imageDetails, substitutionContext)
	if err != nil {
		return nil, fmt.Errorf("get image metadata: %w", err)
	}

	return &config.ImageBuildInfo{
		Dockerfile: parsedDockerfile,
		User:       user,
		Metadata:   imageMetadataConfig,
	}, nil
}

// validateDockerfileTarget ensures a non-empty build target exists in the
// parsed Dockerfile's stages.
func validateDockerfileTarget(parsed *dockerfile.Dockerfile, target string) error {
	if target == "" || parsed.StagesByTarget == nil {
		return nil
	}
	if _, ok := parsed.StagesByTarget[target]; !ok {
		return fmt.Errorf("build target does not exist")
	}
	return nil
}

// resolveDockerfileUser determines the build user, preferring a USER statement
// in the Dockerfile, then the base image's user, then "root".
func resolveDockerfileUser(
	parsed *dockerfile.Dockerfile,
	buildArgs map[string]string,
	imageDetails *config.ImageDetails,
	target string,
) string {
	user := parsed.FindUserStatement(
		buildArgs,
		config.ListToObject(imageDetails.Config.Env),
		target,
	)
	if user == "" {
		user = imageDetails.Config.User
	}
	if user == "" {
		user = "root"
	}
	return user
}

// prebuildLookupParams groups the inputs for locating an existing prebuild image.
type prebuildLookupParams struct {
	parsedConfig      *config.SubstitutedConfig
	extendedBuildInfo *feature.ExtendedBuildInfo
	options           provider.BuildOptions
	prebuildHash      string
	targetArch        string
}

// findPrebuildImage searches the configured prebuild repositories for an image
// matching the prebuild hash and target architecture. It returns the resolved
// BuildInfo when found, or (nil, nil) when no prebuild image is available.
func (r *runner) findPrebuildImage(
	ctx context.Context,
	params *prebuildLookupParams,
) (*config.BuildInfo, error) {
	options := params.options
	devsyCustomizations := config.GetDevsyCustomizations(params.parsedConfig.Config)
	if options.Repository != "" {
		options.PrebuildRepositories = append(options.PrebuildRepositories, options.Repository)
	}
	options.PrebuildRepositories = append(
		options.PrebuildRepositories,
		devsyCustomizations.PrebuildRepository...)

	if len(options.PrebuildRepositories) == 0 {
		log.Debug("no prebuild repositories configured; skipping remote prebuild lookup")
		return nil, nil
	}

	log.Debugf(
		"looking for prebuild image %s in repositories %s",
		params.prebuildHash,
		strings.Join(options.PrebuildRepositories, ","),
	)
	for _, prebuildRepo := range options.PrebuildRepositories {
		prebuildImage := prebuildRepo + ":" + params.prebuildHash
		imageDetails, err := r.lookupPrebuildImage(ctx, prebuildImage, params.targetArch)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			log.Infof(
				"prebuild not used: %s: %s",
				prebuildImage, prebuildMissReason(err, params.targetArch),
			)
			log.Debugf("prebuild lookup error: %v", err)
			continue
		}
		if imageDetails == nil {
			continue
		}

		log.Infof("using prebuilt image %s, skipping the build", prebuildImage)
		return &config.BuildInfo{
			ImageDetails:  imageDetails,
			ImageMetadata: params.extendedBuildInfo.MetadataConfig,
			ImageName:     prebuildImage,
			PrebuildHash:  params.prebuildHash,
			RegistryCache: options.RegistryCache,
			Tags:          options.Tag,
			BuiltLocally:  false, // prebuild repository image, may need a real pull
		}, nil
	}

	log.Info("no usable prebuilt image, building the image")
	return nil, nil
}

func (r *runner) lookupPrebuildImage(
	ctx context.Context,
	prebuildImage, targetArch string,
) (*config.ImageDetails, error) {
	img, err := image.GetImageForArch(ctx, prebuildImage, targetArch)
	if err != nil || img == nil {
		return nil, err
	}

	imageDetails, err := r.inspectImage(ctx, prebuildImage)
	if err != nil {
		return nil, fmt.Errorf("get image details: %w", err)
	}
	return imageDetails, nil
}

func prebuildMissReason(err error, targetArch string) string {
	if registryErr, ok := errors.AsType[*transport.Error](err); ok {
		switch registryErr.StatusCode {
		case http.StatusNotFound:
			return "no image with this tag; the configuration or its build inputs " +
				"differ from what was prebuilt, or nothing was prebuilt yet"
		case http.StatusUnauthorized, http.StatusForbidden:
			return "the registry refused access; log in to it with docker login"
		}
	}
	if strings.Contains(err.Error(), "no child with platform") {
		return "the prebuilt image has no linux/" + targetArch + " variant"
	}
	return err.Error()
}

func hasPrebuildRepository(
	parsedConfig *config.SubstitutedConfig,
	options provider.BuildOptions,
) bool {
	return len(options.PrebuildRepositories) > 0 ||
		len(config.GetDevsyCustomizations(parsedConfig.Config).PrebuildRepository) > 0
}

// buildImageParams groups the inputs for building a dockerfile-backed image.
type buildImageParams struct {
	parsedConfig        *config.SubstitutedConfig
	substitutionContext *config.SubstitutionContext
	buildInfo           *config.ImageBuildInfo
	extendedBuildInfo   *feature.ExtendedBuildInfo
	dockerfilePath      string
	dockerfileContent   string
	options             provider.BuildOptions
}

func (r *runner) buildImage(
	ctx context.Context,
	params *buildImageParams,
) (*config.BuildInfo, error) {
	parsedConfig := params.parsedConfig
	options := params.options

	if err := checkBuildTrust(ctx, params); err != nil {
		return nil, err
	}
	targetArch, err := r.driver.TargetArchitecture(ctx, r.id)
	if err != nil {
		return nil, err
	}

	prebuildHash, err := config.CalculatePrebuildHash(config.PrebuildHashParams{
		Config:            parsedConfig.Config,
		Platform:          options.Platform,
		Architecture:      targetArch,
		ContextPath:       config.GetContextPath(parsedConfig.Config),
		DockerfilePath:    params.dockerfilePath,
		DockerfileContent: params.dockerfileContent,
		BuildInfo:         params.buildInfo,
	})
	if err != nil {
		return nil, err
	}

	// check if there is a prebuild image
	if !options.ForceDockerless && !options.ForceBuild {
		prebuilt, err := r.findPrebuildImage(ctx, &prebuildLookupParams{
			parsedConfig:      parsedConfig,
			extendedBuildInfo: params.extendedBuildInfo,
			options:           options,
			prebuildHash:      prebuildHash,
			targetArch:        targetArch,
		})
		if err != nil {
			return nil, err
		}
		if prebuilt != nil {
			buildkit.RecordSkipped(ctx, "prebuild", "prebuild_reused")
			return prebuilt, nil
		}
	}

	var buildInfo *config.BuildInfo
	err = status.Run(
		ctx,
		r.reporter,
		status.Operation{Phase: status.PhaseBuildingImage},
		func(ctx context.Context) error {
			var buildErr error
			buildInfo, buildErr = r.executeBuild(ctx, params, prebuildHash, targetArch)
			return buildErr
		},
	)
	return buildInfo, err
}

// executeBuild dispatches the actual image build to the appropriate backend:
// the dockerless fallback (non-docker driver) or the docker driver.
func (r *runner) executeBuild(
	ctx context.Context,
	params *buildImageParams,
	prebuildHash, targetArch string,
) (*config.BuildInfo, error) {
	options := params.options

	// Without an image backend, builds use the existing dockerless fallback.
	if options.ForceDockerless || r.imageBackend == nil {
		if r.workspaceConfig.Agent.Dockerless.Disabled == pkgconfig.BoolTrue {
			return nil, fmt.Errorf(
				"cannot build devcontainer because driver is non-docker and dockerless fallback is disabled",
			)
		}

		buildInfo, err := dockerlessFallback(&dockerlessFallbackParams{
			localWorkspaceFolder:     r.localWorkspaceFolder,
			containerWorkspaceFolder: params.substitutionContext.ContainerWorkspaceFolder,
			parsedConfig:             params.parsedConfig,
			buildInfo:                params.buildInfo,
			extendedBuildInfo:        params.extendedBuildInfo,
			dockerfilePath:           params.dockerfilePath,
			dockerfileContent:        params.dockerfileContent,
			options:                  options,
		})
		if err == nil {
			r.generatedBuildArtifacts = buildInfo.GeneratedBuildArtifacts
			r.generatedBuildContext = buildInfo.GeneratedBuildContext
		}
		return buildInfo, err
	}

	return r.imageBackend.BuildDevContainer(ctx, driver.BuildRequest{
		PrebuildHash:         prebuildHash,
		ParsedConfig:         params.parsedConfig,
		ExtendedBuildInfo:    params.extendedBuildInfo,
		DockerfilePath:       params.dockerfilePath,
		DockerfileContent:    params.dockerfileContent,
		LocalWorkspaceFolder: r.localWorkspaceFolder,
		Options:              options,
	})
}

func (r *runner) buildDevImageCompose(
	ctx context.Context,
	parsedConfig *config.SubstitutedConfig,
	substitutionContext *config.SubstitutionContext,
	options provider.BuildOptions,
) (*config.BuildInfo, error) {
	if hasPrebuildRepository(parsedConfig, options) {
		log.Info("prebuild not used: prebuilt images are not looked up for Docker Compose")
	}

	composeHelper, err := r.composeHelper()
	if err != nil {
		return nil, fmt.Errorf("find docker compose: %w", err)
	}

	projFiles, err := r.dockerComposeProjectFiles(parsedConfig)
	if err != nil {
		return nil, err
	}

	project, err := r.loadComposeProject(ctx, composeHelper, parsedConfig, projFiles)
	if err != nil {
		return nil, err
	}

	composeService, originalImageName, err := resolveComposeServiceImage(
		project,
		composeHelper,
		parsedConfig.Config.Service,
	)
	if err != nil {
		return nil, err
	}

	extendResult, err := r.buildAndExtendDockerCompose(ctx, &buildAndExtendParams{
		parsedConfig:        parsedConfig,
		substitutionContext: substitutionContext,
		project:             project,
		composeHelper:       composeHelper,
		composeService:      &composeService,
		globalArgs:          projFiles.composeGlobalArgs,
		featureSecretsFile:  options.FeatureSecretsFile,
		pull:                options.Pull,
		noCache:             options.NoCache,
		frozenLockfile:      options.FrozenLockfile,
		noLockfile:          options.NoLockfile,
	})
	if err != nil {
		return nil, fmt.Errorf("build and extend docker-compose: %w", err)
	}

	return r.composeBuildInfo(ctx, extendResult, originalImageName, options)
}

// composeBuildInfo resolves the final image for a compose build and assembles
// the resulting BuildInfo. Compose builds do not compute a prebuild hash, so the
// image tag is used as the PrebuildHash fallback.
func (r *runner) composeBuildInfo(
	ctx context.Context,
	extendResult composeExtendResult,
	originalImageName string,
	options provider.BuildOptions,
) (*config.BuildInfo, error) {
	currentImageName := extendResult.buildImageName
	if currentImageName == "" {
		currentImageName = originalImageName
	}

	imageDetails, err := r.inspectImage(ctx, currentImageName)
	if err != nil {
		return nil, fmt.Errorf("inspect image: %w", err)
	}

	imageTag, err := r.getImageTag(ctx, imageDetails.ID)
	if err != nil {
		return nil, fmt.Errorf("inspect image: %w", err)
	}

	return &config.BuildInfo{
		ImageDetails:  imageDetails,
		ImageMetadata: extendResult.imageMetadata,
		ImageName:     currentImageName,
		PrebuildHash:  imageTag,
		RegistryCache: options.RegistryCache,
		Tags:          options.Tag,
		BuiltLocally: extendResult.buildImageName != "" &&
			currentImageName == extendResult.buildImageName,
	}, nil
}

// dockerlessFallbackParams groups the inputs for the dockerless build fallback.
type dockerlessFallbackParams struct {
	localWorkspaceFolder     string
	containerWorkspaceFolder string
	parsedConfig             *config.SubstitutedConfig
	buildInfo                *config.ImageBuildInfo
	extendedBuildInfo        *feature.ExtendedBuildInfo
	dockerfilePath           string
	dockerfileContent        string
	options                  provider.BuildOptions
}

// dockerlessFallback stages the devsy build files and returns the dockerless BuildInfo.
func dockerlessFallback(params *dockerlessFallbackParams) (*config.BuildInfo, error) {
	parsedConfig := params.parsedConfig
	extendedBuildInfo := params.extendedBuildInfo

	workspaceRoot, contextPath, err := config.CanonicalWorkspacePath(
		params.localWorkspaceFolder,
		config.GetContextPath(parsedConfig.Config),
	)
	if err != nil {
		return nil, err
	}
	devsyInternalFolder, err := createDevsyFolder(params.localWorkspaceFolder, contextPath)
	if err != nil {
		return nil, err
	}

	if extendedBuildInfo.FeaturesBuildInfo != nil {
		err = validateFeaturesFolder(
			params.localWorkspaceFolder,
			extendedBuildInfo.FeaturesBuildInfo.FeaturesFolder,
			devsyInternalFolder,
		)
		if err != nil {
			return nil, err
		}
	}

	devsyDockerfile, err := writeDevsyDockerfile(params, devsyInternalFolder)
	if err != nil {
		return nil, err
	}

	artifacts, err := dockerlessArtifactManifest(devsyDockerfile, extendedBuildInfo)
	if err != nil {
		return nil, err
	}

	dockerless, err := dockerlessContainerBuild(
		params,
		workspaceRoot,
		contextPath,
		devsyDockerfile,
	)
	if err != nil {
		return nil, err
	}
	return &config.BuildInfo{
		GeneratedBuildArtifacts: artifacts,
		GeneratedBuildContext:   contextPath,
		ImageMetadata:           extendedBuildInfo.MetadataConfig,
		Dockerless:              dockerless,
		RegistryCache:           params.options.RegistryCache,
		Tags:                    params.options.Tag,
	}, nil
}

// createDevsyFolder validates the devsy folder inside the build context and creates it.
func createDevsyFolder(localWorkspaceFolder, contextPath string) (string, error) {
	devsyInternalFolder := filepath.Join(contextPath, config.DevsyContextFeatureFolder)
	if err := validateGeneratedArtifactDestination(
		localWorkspaceFolder,
		devsyInternalFolder,
	); err != nil {
		return "", err
	}
	// #nosec G301 -- TODO Consider using a more secure permission setting and ownership if needed.
	err := os.MkdirAll(devsyInternalFolder, 0o755)
	if err != nil {
		return "", fmt.Errorf("create devsy folder: %w", err)
	}
	return devsyInternalFolder, nil
}

// validateFeaturesFolder checks that the generated feature folder is the devsy folder.
func validateFeaturesFolder(localWorkspaceFolder, featureFolder, devsyInternalFolder string) error {
	_, canonicalFeatureFolder, pathErr := config.CanonicalWorkspacePath(
		localWorkspaceFolder,
		featureFolder,
	)
	if pathErr != nil || canonicalFeatureFolder != devsyInternalFolder {
		return fmt.Errorf("generated feature directory does not match the build context")
	}
	return validateGeneratedArtifactDestination(
		localWorkspaceFolder,
		filepath.Join(featureFolder, "Dockerfile-with-features"),
	)
}

// writeDevsyDockerfile returns the rewritten Dockerfile path, or writes the original
// Dockerfile into the devsy folder when RewriteDockerfile returns no path.
func writeDevsyDockerfile(
	params *dockerlessFallbackParams,
	devsyInternalFolder string,
) (string, error) {
	devsyDockerfile, err := build.RewriteDockerfile(
		params.dockerfilePath, params.dockerfileContent, params.extendedBuildInfo,
	)
	if err != nil {
		return "", fmt.Errorf("rewrite dockerfile: %w", err)
	}
	if devsyDockerfile != "" {
		return devsyDockerfile, nil
	}
	devsyDockerfile = filepath.Join(devsyInternalFolder, "Dockerfile-without-features")
	err = validateGeneratedArtifactDestination(params.localWorkspaceFolder, devsyDockerfile)
	if err != nil {
		return "", err
	}
	err = os.WriteFile(devsyDockerfile, []byte(params.dockerfileContent), 0o600)
	if err != nil {
		return "", fmt.Errorf("write devsy dockerfile: %w", err)
	}
	return devsyDockerfile, nil
}

// dockerlessContainerBuild maps the generated paths into the container and resolves
// build args and target.
func dockerlessContainerBuild(
	params *dockerlessFallbackParams,
	workspaceRoot, contextPath, devsyDockerfile string,
) (*config.BuildInfoDockerless, error) {
	_, containerDockerfilePath, err := config.CanonicalWorkspacePath(
		params.localWorkspaceFolder,
		devsyDockerfile,
	)
	if err != nil {
		return nil, err
	}
	containerContext, containerDockerfile := getContainerContextAndDockerfile(
		workspaceRoot,
		params.containerWorkspaceFolder,
		contextPath,
		containerDockerfilePath,
	)
	buildArgs, target := build.GetBuildArgsAndTarget(params.parsedConfig, params.extendedBuildInfo)
	return &config.BuildInfoDockerless{
		Context:    containerContext,
		Dockerfile: containerDockerfile,
		BuildArgs:  buildArgs,
		Target:     target,
		User:       params.buildInfo.User,
	}, nil
}

func getContainerContextAndDockerfile(
	localWorkspaceFolder, containerWorkspaceFolder, contextPath, devsyDockerfile string,
) (string, string) {
	prefixPath := path.Clean(filepath.ToSlash(localWorkspaceFolder))
	containerContext := path.Join(
		containerWorkspaceFolder,
		strings.TrimPrefix(path.Clean(filepath.ToSlash(contextPath)), prefixPath),
	)
	containerDockerfile := path.Join(
		containerWorkspaceFolder,
		strings.TrimPrefix(path.Clean(filepath.ToSlash(devsyDockerfile)), prefixPath),
	)
	return containerContext, containerDockerfile
}

func cleanupBuildInformation(c *config.DevContainerConfig) {
	config.RemoveBuildArtifacts(config.GetContextPath(c))
}

func featureSecretOpts(options provider.BuildOptions) *feature.SecretOptions {
	opts := &feature.SecretOptions{
		SecretsFile: options.FeatureSecretsFile,
		Prompter:    &feature.TerminalSecretPrompter{},
	}
	return opts
}

// Later additions must not acquire ignore exceptions.
func dockerlessArtifactManifest(
	dockerfile string,
	extended *feature.ExtendedBuildInfo,
) ([]config.GeneratedBuildArtifact, error) {
	paths, err := generatedArtifactFiles(dockerfile, extended)
	if err != nil {
		return nil, err
	}
	var artifacts []config.GeneratedBuildArtifact
	seen := map[string]bool{}
	for _, p := range paths {
		if seen[p] {
			continue
		}
		seen[p] = true
		artifact, err := recordGeneratedArtifact(p)
		if err != nil {
			return nil, err
		}
		artifacts = append(artifacts, artifact)
	}
	return artifacts, nil
}

func generatedArtifactFiles(
	dockerfile string,
	extended *feature.ExtendedBuildInfo,
) ([]string, error) {
	paths := []string{dockerfile}
	if extended.FeaturesBuildInfo == nil {
		return paths, nil
	}
	err := filepath.WalkDir(
		extended.FeaturesBuildInfo.FeaturesFolder,
		func(p string, entry fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			include, err := includeGeneratedArtifactEntry(p, entry)
			if err != nil {
				return err
			}
			if include {
				paths = append(paths, p)
			}
			return nil
		},
	)
	if err != nil {
		return nil, fmt.Errorf("record generated feature files: %w", err)
	}
	return paths, nil
}

func includeGeneratedArtifactEntry(p string, entry fs.DirEntry) (bool, error) {
	if !entry.IsDir() {
		return true, nil
	}
	entries, err := os.ReadDir(p)
	return len(entries) == 0, err
}

func recordGeneratedArtifact(p string) (config.GeneratedBuildArtifact, error) {
	info, err := os.Lstat(p)
	if err != nil {
		return config.GeneratedBuildArtifact{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(p)
		return config.GeneratedBuildArtifact{Path: p, LinkTarget: target}, err
	}
	if info.IsDir() {
		return config.GeneratedBuildArtifact{Path: p, Directory: true}, nil
	}
	if !info.Mode().IsRegular() {
		return config.GeneratedBuildArtifact{}, fmt.Errorf(
			"generated build artifact %q is not a regular file",
			p,
		)
	}
	// #nosec G304 -- files produced by the current build.
	f, err := os.Open(p)
	if err != nil {
		return config.GeneratedBuildArtifact{}, err
	}
	h := sha256.New()
	_, err = io.Copy(h, f)
	closeErr := f.Close()
	if err != nil {
		return config.GeneratedBuildArtifact{}, err
	}
	if closeErr != nil {
		return config.GeneratedBuildArtifact{}, closeErr
	}
	return config.GeneratedBuildArtifact{Path: p, SHA256: fmt.Sprintf("%x", h.Sum(nil))}, nil
}

func validateGeneratedArtifactDestination(workspace, destination string) error {
	root, absolute, err := config.CanonicalWorkspacePath(workspace, destination)
	if err != nil {
		return err
	}
	relative, err := filepath.Rel(root, absolute)
	if err != nil {
		return fmt.Errorf(
			"generated build artifact destination %q is outside workspace",
			destination,
		)
	}
	return rejectArtifactDestinationSymlinks(root, relative)
}

func rejectArtifactDestinationSymlinks(root, relative string) error {
	current := root
	components := append([]string{""}, strings.Split(relative, string(filepath.Separator))...)
	for _, component := range components {
		current = filepath.Join(current, component)
		info, err := os.Lstat(current)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("generated build artifact destination %q contains a symlink", current)
		}
	}
	return nil
}
