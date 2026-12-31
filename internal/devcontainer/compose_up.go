package devcontainer

import (
	"cmp"
	"maps"
	"reflect"
	"strings"

	composetypes "github.com/compose-spec/compose-go/v2/types"
	"github.com/devsy-org/devsy/internal/compose"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/log"
	"gopkg.in/yaml.v3"
)

// composeLabelEscaper doubles "$" so Compose does not interpolate it as a
// variable reference. "$" is the only special character: labels are written as
// YAML and the compose CLI runs via argv (no shell), so escaping anything else
// (e.g. "'") would corrupt the stored value.
var composeLabelEscaper = strings.NewReplacer("$", "$$")

func escapeComposeLabelValue(value string) string {
	return composeLabelEscaper.Replace(value)
}

func (r *runner) extendedDockerComposeUp(params *composeUpParams) (string, error) {
	mounts, err := r.withSecretsMount(params.mergedConfig.Mounts, params.secretsMountRequired)
	if err != nil {
		return "", err
	}
	params.mergedConfig.Mounts = mounts

	dockerComposeUpProject := r.generateDockerComposeUpProject(params)
	dockerComposeData, err := yaml.Marshal(dockerComposeUpProject)
	if err != nil {
		return "", err
	}

	dockerComposePath, err := r.writeComposeOverrideFile(
		FeaturesStartOverrideFilePrefix,
		dockerComposeData,
	)
	if err != nil {
		return "", err
	}

	log.Debugf(
		"Creating docker-compose up %s with content:\n %s",
		dockerComposePath,
		string(dockerComposeData),
	)

	return dockerComposePath, nil
}

func (r *runner) generateDockerComposeUpProject(params *composeUpParams) *composetypes.Project {
	mergedConfig := params.mergedConfig
	composeService := params.composeService

	userEntrypoint, userCommand := resolveServiceEntrypoint(
		mergedConfig,
		composeService,
		params.imageDetails,
	)

	containerEnv := r.overrideContainerEnv(mergedConfig)

	overrideService := &composetypes.ServiceConfig{
		Name:        composeService.Name,
		Entrypoint:  buildOverrideEntrypoint(mergedConfig, userEntrypoint),
		Environment: r.composeContainerEnvironment(containerEnv),
		Init:        mergedConfig.Init,
		CapAdd:      mergedConfig.CapAdd,
		SecurityOpt: mergedConfig.SecurityOpt,
		Labels:      r.buildServiceLabels(params.additionalLabels),
	}
	r.applyComposeServiceOverrides(params, overrideService, userCommand)

	project := &composetypes.Project{
		Volumes: namedVolumesFromMounts(mergedConfig.Mounts),
	}
	if params.userNamespace != "" && composeService.UserNSMode == "" {
		overrideService.UserNSMode = params.userNamespace
		project.Extensions = composetypes.Extensions{
			"x-podman": map[string]bool{"in_pod": false},
		}
	}
	project.Services = map[string]composetypes.ServiceConfig{
		overrideService.Name: *overrideService,
	}
	return project
}

func (r *runner) applyComposeServiceOverrides(
	params *composeUpParams,
	overrideService *composetypes.ServiceConfig,
	userCommand []string,
) {
	mergedConfig := params.mergedConfig
	if params.originalImageName != params.overrideImageName {
		overrideService.Image = params.overrideImageName
	}
	if params.pinImage {
		overrideService.PullPolicy = composetypes.PullPolicyNever
	}

	if !reflect.DeepEqual(userCommand, params.composeService.Command) {
		overrideService.Command = userCommand
	}

	if mergedConfig.ContainerUser != "" {
		overrideService.User = mergedConfig.ContainerUser
	}

	if mergedConfig.Privileged != nil {
		overrideService.Privileged = *mergedConfig.Privileged
	}

	gpuSupportEnabled := r.resolveComposeGPUAvailability(params.composeHelper)
	r.configureGPUResources(params.parsedConfig, gpuSupportEnabled, overrideService)

	for _, mount := range mergedConfig.Mounts {
		overrideService.Volumes = append(
			overrideService.Volumes,
			mountToServiceVolumeConfig(mount),
		)
	}
}

func composeContainerUser(
	mergedConfig *config.MergedDevContainerConfig,
	composeService *composetypes.ServiceConfig,
	imageDetails *config.ImageDetails,
) string {
	imageUser := ""
	if imageDetails != nil {
		imageUser = imageDetails.Config.User
	}
	return cmp.Or(
		mergedConfig.RemoteUser,
		mergedConfig.ContainerUser,
		composeService.User,
		imageUser,
	)
}

// overrideContainerEnv copies the env so the workspace identity does not leak
// into the shared merged config.
func (r *runner) overrideContainerEnv(
	mergedConfig *config.MergedDevContainerConfig,
) map[string]string {
	containerEnv := make(map[string]string, len(mergedConfig.ContainerEnv)+2)
	maps.Copy(containerEnv, mergedConfig.ContainerEnv)
	r.addWorkspaceEnvVars(containerEnv)
	addTelemetryOptOut(containerEnv)
	return containerEnv
}

// ContainerEnv has already undergone devcontainer substitution. Discovered
// values are data and must survive Compose's later interpolation unchanged.
func (r *runner) composeContainerEnvironment(env map[string]string) composetypes.MappingWithEquals {
	if r.wslgSnapshot == nil {
		return mappingFromMap(env)
	}
	escaped := make(map[string]string, len(env))
	for key, value := range env {
		escaped[key] = composeLabelEscaper.Replace(value)
	}
	return mappingFromMap(escaped)
}

// resolveServiceEntrypoint determines the effective entrypoint and command for
// the overridden service. When OverrideCommand is set both are cleared so the
// devcontainer entrypoint takes over; otherwise the service values fall back to
// the image's own entrypoint and command.
func resolveServiceEntrypoint(
	mergedConfig *config.MergedDevContainerConfig,
	composeService *composetypes.ServiceConfig,
	imageDetails *config.ImageDetails,
) (entrypoint, command []string) {
	entrypoint = composeService.Entrypoint
	command = composeService.Command

	if mergedConfig.OverrideCommand != nil && *mergedConfig.OverrideCommand {
		return []string{}, []string{}
	}

	if len(entrypoint) == 0 {
		entrypoint = imageDetails.Config.Entrypoint
	}
	if len(command) == 0 {
		command = imageDetails.Config.Cmd
	}
	return entrypoint, command
}

// buildOverrideEntrypoint wraps the user entrypoint in the devcontainer startup
// shim that runs the configured entrypoint scripts before exec'ing the user
// command.
func buildOverrideEntrypoint(
	mergedConfig *config.MergedDevContainerConfig,
	userEntrypoint []string,
) composetypes.ShellCommand {
	statements := []string{
		startScriptEchoStatement,
		startScriptTrapStatement,
	}
	statements = append(statements, mergedConfig.Entrypoints...)
	// "$$@" keeps a literal "$@" after compose's variable interpolation; see composeLabelEscaper.
	statements = append(statements, `exec "$$@"`, DefaultEntrypoint)
	entrypoint := composetypes.ShellCommand{
		shShellPath,
		"-c",
		joinShellStatements(statements...),
		"-",
	}
	return append(entrypoint, userEntrypoint...)
}

// buildServiceLabels assembles the labels for the overridden service. ID labels
// (or the default ID label) identify the workspace, and any additional labels
// are merged in. All values are escaped to prevent compose variable expansion.
func (r *runner) buildServiceLabels(additionalLabels map[string]string) composetypes.Labels {
	labels := composetypes.Labels{}
	if len(r.idLabels) > 0 {
		if r.workspaceConfig != nil && r.workspaceConfig.Agent.Local == pkgconfig.BoolTrue {
			labels[pkgconfig.DockerWorkspaceIDLabel] = escapeComposeLabelValue(r.id)
		}
		for _, l := range r.idLabels {
			k, v, _ := strings.Cut(l, "=")
			labels[k] = escapeComposeLabelValue(v)
		}
	} else {
		labels[pkgconfig.DevcontainerIDLabel] = r.id
	}
	for k, v := range additionalLabels {
		labels.Add(k, escapeComposeLabelValue(v))
	}
	return labels
}

// namedVolumesFromMounts collects the named volumes referenced by the merged
// mounts so they can be declared at the project level. Returns nil when no
// volume-type mounts are present.
func namedVolumesFromMounts(mounts []*config.Mount) map[string]composetypes.VolumeConfig {
	var volumes map[string]composetypes.VolumeConfig
	for _, m := range mounts {
		// Only named volumes are declared at the project level; anonymous
		// volumes (empty source) stay service-scoped.
		if m.Type != composetypes.VolumeTypeVolume || m.Source == "" {
			continue
		}
		if volumes == nil {
			volumes = map[string]composetypes.VolumeConfig{}
		}
		volumes[m.Source] = composetypes.VolumeConfig{
			Name:     m.Source,
			External: composetypes.External(m.External),
		}
	}
	return volumes
}

func (r *runner) resolveComposeGPUAvailability(composeHelper *compose.ComposeHelper) bool {
	switch r.workspaceConfig.CLIOptions.GPUAvailability {
	case stringTrue:
		return true
	case stringFalse:
		return false
	default:
		available, _ := composeHelper.Docker.GPUSupportEnabled()
		return available
	}
}

func (r *runner) configureGPUResources(
	parsedConfig *config.SubstitutedConfig,
	gpuSupportEnabled bool,
	overrideService *composetypes.ServiceConfig,
) {
	if parsedConfig.Config.HostRequirements != nil {
		enableGPU, warnIfMissing := parsedConfig.Config.HostRequirements.ShouldEnableGPU(
			gpuSupportEnabled,
		)
		if enableGPU {
			overrideService.Deploy = &composetypes.DeployConfig{
				Resources: composetypes.Resources{
					Reservations: &composetypes.Resource{
						Devices: []composetypes.DeviceRequest{
							{
								Capabilities: []string{"gpu"},
							},
						},
					},
				},
			}
		}
		if warnIfMissing {
			log.Warn("GPU required but not available on host")
		}
	}
}
