package devcontainer

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/devsy-org/devsy/internal/imagepolicy"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/provider"
)

const (
	dockerImageContext = "docker-image://"
	imageMount         = "image"
)

var valuelessRunArgs = []string{
	"-i", "-t", "-it", "--init", "--interactive", "--no-healthcheck", "--privileged",
	"--read-only", "--rm", "--tty",
}

func (r *runner) imagePolicy() (imagepolicy.Policy, error) {
	if r.workspaceConfig == nil || r.workspaceConfig.Workspace == nil {
		return nil, nil
	}
	return imagepolicy.Parse(r.workspaceConfig.Workspace.AllowedImages)
}

// checkAllowedImages refuses a configuration that would take files from an
// image the workspace may not use. It runs before anything is pulled or built.
func (r *runner) checkAllowedImages(
	ctx context.Context,
	parsed *config.SubstitutedConfig,
	options provider.BuildOptions,
) error {
	policy, err := r.imagePolicy()
	if err != nil || len(policy) == 0 {
		return err
	}
	if parsed.Config.ContainerID != "" {
		return imagepolicy.Refuse("the image of an existing container cannot be checked")
	}
	if err := checkContainerSettings(parsed.Config); err != nil {
		return err
	}
	if err := checkCacheSources(policy, parsed.Config, options); err != nil {
		return err
	}
	return r.checkBaseImages(ctx, policy, parsed)
}

func (r *runner) checkBaseImages(
	ctx context.Context,
	policy imagepolicy.Policy,
	parsed *config.SubstitutedConfig,
) error {
	conf := parsed.Config
	switch {
	case isDockerFileConfig(conf):
		return r.checkDockerfileImages(policy, conf)
	case isDockerComposeConfig(conf):
		return r.checkComposeImages(ctx, policy, parsed)
	default:
		return policy.Check(conf.Image)
	}
}

// checkContainerSettings refuses settings that could name an image where Devsy
// cannot see it. A run argument that is not a flag, or a flag that takes the
// next argument as its value, can change which image Docker runs.
func checkContainerSettings(conf *config.DevContainerConfig) error {
	for _, arg := range conf.RunArgs {
		joined := strings.HasPrefix(arg, "--") && strings.Contains(arg, "=")
		if !joined && !slices.Contains(valuelessRunArgs, arg) {
			return imagepolicy.Refuse("write the run argument %q as --flag=value", arg)
		}
	}
	if slices.ContainsFunc(mountArguments(conf), isImageMount) {
		return imagepolicy.Refuse("an image mount cannot be checked")
	}
	if conf.Build != nil && len(conf.Build.Options) > 0 {
		return imagepolicy.Refuse("build.options can change what the image is built from")
	}
	return nil
}

func mountArguments(conf *config.DevContainerConfig) []string {
	arguments := slices.Clone(conf.RunArgs)
	for _, mount := range conf.Mounts {
		if mount != nil {
			arguments = append(arguments, mount.String())
		}
	}
	if conf.WorkspaceMount != nil {
		arguments = append(arguments, *conf.WorkspaceMount)
	}
	return arguments
}

func isImageMount(argument string) bool {
	return strings.Contains(argument, "type="+imageMount)
}

func checkCacheSources(
	policy imagepolicy.Policy,
	conf *config.DevContainerConfig,
	options provider.BuildOptions,
) error {
	sources := slices.Concat(options.CacheFrom, []string(conf.GetCacheFrom()))
	if options.RegistryCache != "" {
		sources = append(sources, options.RegistryCache)
	}
	for _, source := range sources {
		if err := policy.Check(source); err != nil {
			return fmt.Errorf("build cache: %w", err)
		}
	}
	return nil
}

func (r *runner) checkDockerfileImages(
	policy imagepolicy.Policy,
	conf *config.DevContainerConfig,
) error {
	path, err := r.getDockerfilePath(conf)
	if err != nil {
		return err
	}
	content, err := os.ReadFile(path) // #nosec G304 -- the workspace's own Dockerfile
	if err != nil {
		return err
	}
	return policy.Dockerfile(content, conf.GetArgs())
}

func (r *runner) checkComposeImages(
	ctx context.Context,
	policy imagepolicy.Policy,
	parsed *config.SubstitutedConfig,
) error {
	helper, err := r.composeHelper()
	if err != nil {
		return fmt.Errorf("find docker compose: %w", err)
	}
	files, err := r.dockerComposeProjectFiles(parsed)
	if err != nil {
		return fmt.Errorf("get compose/env files: %w", err)
	}
	project, err := r.loadComposeProject(ctx, helper, parsed, files)
	if err != nil {
		return err
	}
	return checkComposeProject(policy, project)
}

func checkComposeProject(policy imagepolicy.Policy, project *composetypes.Project) error {
	// A service behind a profile still starts when runServices names it.
	services := composetypes.Services{}
	maps.Copy(services, project.DisabledServices)
	maps.Copy(services, project.Services)
	for _, name := range slices.Sorted(maps.Keys(services)) {
		service := services[name]
		if err := checkComposeService(policy, &service); err != nil {
			return fmt.Errorf("compose service %s: %w", name, err)
		}
	}
	return nil
}

func checkComposeService(
	policy imagepolicy.Policy,
	service *composetypes.ServiceConfig,
) error {
	if err := checkImageVolumes(policy, service.Volumes); err != nil {
		return err
	}
	if service.Provider != nil {
		return imagepolicy.Refuse("a provider service cannot be checked")
	}
	if service.Build == nil {
		return policy.Check(service.Image)
	}
	// Compose tries to pull the image of a service before building it.
	if service.Image != "" && service.PullPolicy != composetypes.PullPolicyBuild {
		if err := policy.Check(service.Image); err != nil {
			return fmt.Errorf("%w (set pull_policy: build to only build it)", err)
		}
	}
	return checkComposeBuild(policy, service.Build)
}

func checkImageVolumes(
	policy imagepolicy.Policy,
	volumes []composetypes.ServiceVolumeConfig,
) error {
	for _, volume := range volumes {
		if volume.Type == imageMount {
			if err := policy.Check(volume.Source); err != nil {
				return err
			}
		}
	}
	return nil
}

func checkComposeBuild(policy imagepolicy.Policy, build *composetypes.BuildConfig) error {
	for _, source := range build.CacheFrom {
		if err := policy.Check(source); err != nil {
			return fmt.Errorf("build cache: %w", err)
		}
	}
	for name, source := range build.AdditionalContexts {
		if err := checkBuildContext(policy, name, source); err != nil {
			return err
		}
	}
	content, err := composeDockerfile(build)
	if err != nil {
		return err
	}
	return policy.Dockerfile(content, mappingToMap(build.Args))
}

func checkBuildContext(policy imagepolicy.Policy, name, source string) error {
	if image, ok := strings.CutPrefix(source, dockerImageContext); ok {
		return policy.Check(image)
	}
	if strings.Contains(source, "://") && !strings.HasPrefix(source, "service:") {
		return imagepolicy.Refuse("the build context %s (%s) cannot be checked", name, source)
	}
	return nil
}

func composeDockerfile(build *composetypes.BuildConfig) ([]byte, error) {
	if build.DockerfileInline != "" {
		return []byte(build.DockerfileInline), nil
	}
	if strings.Contains(build.Context, "://") || strings.HasPrefix(build.Context, "git@") {
		return nil, imagepolicy.Refuse(
			"the remote build context %s cannot be checked",
			build.Context,
		)
	}
	name := build.Dockerfile
	if name == "" {
		name = "Dockerfile"
	}
	if !filepath.IsAbs(name) {
		name = filepath.Join(build.Context, name)
	}
	return os.ReadFile(filepath.Clean(name))
}
