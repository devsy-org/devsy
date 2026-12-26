package config

import (
	"errors"
	"maps"
	"slices"

	"github.com/devsy-org/devsy/internal/clierr"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
)

const UserLabel = pkgconfig.DockerUserLabel

// ErrNoAgentResult indicates the agent exited without forwarding a result.
var ErrNoAgentResult = errors.New("agent exited without sending a result")

// Err returns the structured error the agent forwarded in this result, or nil
// if the result carries no error. A nil receiver returns nil so callers can
// check the transport error separately.
func (r *Result) Err() error {
	if r == nil || r.Error == "" {
		return nil
	}
	if r.RecoveryAvailable {
		return clierr.Recoverable(errors.New(r.Error))
	}
	return errors.New(r.Error)
}

type Result struct {
	// GeneratedBuildArtifacts is local transfer authority, never accepted from a remote result.
	GeneratedBuildContext   string                   `json:"-"`
	GeneratedBuildArtifacts []GeneratedBuildArtifact `json:"-"`

	// AgentExit names an agent command failure that happened after the result
	// was delivered. It is local only and never part of the saved result.
	AgentExit string `json:"-"`

	DevContainerConfigWithPath *DevContainerConfigWithPath `json:"DevContainerConfigWithPath"`
	MergedConfig               *MergedDevContainerConfig   `json:"MergedConfig"`
	SubstitutionContext        *SubstitutionContext        `json:"SubstitutionContext"`
	ContainerDetails           *ContainerDetails           `json:"ContainerDetails"`
	HostWarnings               []string                    `json:"HostWarnings,omitempty"`
	RecoveryContainer          bool                        `json:"RecoveryContainer,omitempty"`
	Error                      string                      `json:"Error,omitempty"`
	RecoveryAvailable          bool                        `json:"RecoveryAvailable,omitempty"`
	UntrustedSettings          []string                    `json:"UntrustedSettings,omitempty"`
	DefaultRemotePath          bool                        `json:"DefaultRemotePath,omitempty"`
}

type DevContainerConfigWithPath struct {
	// Config is the devcontainer.json config
	Config *DevContainerConfig `json:"config,omitempty"`

	// Path is relative to the content root, before any Git subpath.
	Path string `json:"path,omitempty"`
}

func GetWorkspaceMount(result *Result) *Mount {
	if result == nil || result.SubstitutionContext == nil ||
		result.SubstitutionContext.WorkspaceMount == "" {
		return nil
	}
	workspaceMount := ParseMount(result.SubstitutionContext.WorkspaceMount)
	return &workspaceMount
}

func GetMounts(result *Result) []*Mount {
	var mounts []*Mount
	if workspaceMount := GetWorkspaceMount(result); workspaceMount != nil {
		mounts = append(mounts, workspaceMount)
	}
	if result == nil || result.MergedConfig == nil {
		return mounts
	}
	for _, m := range result.MergedConfig.Mounts {
		if m != nil && m.Type == "bind" {
			mounts = append(mounts, m)
		}
	}

	return mounts
}

// GetContainerID returns the container ID from a result, or "" when absent.
func GetContainerID(result *Result) string {
	if result != nil && result.ContainerDetails != nil {
		return result.ContainerDetails.ID
	}
	return ""
}

func (r *Result) WorkspaceFolder() string {
	if r == nil {
		return ""
	}
	if r.MergedConfig != nil && r.MergedConfig.WorkspaceFolder != "" {
		return r.MergedConfig.WorkspaceFolder
	}
	if r.SubstitutionContext != nil {
		return r.SubstitutionContext.ContainerWorkspaceFolder
	}
	return ""
}

// GetRemoteUser resolves the user tools and the IDE run as inside the
// container, in spec priority order: remoteUser, then containerUser
// (the spec's default is "the user the container as a whole is
// running as"), then the image-derived devsy.user label and Docker-inspect
// user. Falls back to root.
func GetRemoteUser(result *Result) string {
	if result == nil {
		return remoteUserRoot
	}
	if user := userFromConfig(result); user != "" {
		return user
	}
	if user := userFromContainer(result); user != "" {
		return user
	}
	return remoteUserRoot
}

const remoteUserRoot = "root"

// userFromConfig returns the config-declared users: remoteUser first, then
// containerUser, which overrides the image user the container starts with.
func userFromConfig(result *Result) string {
	if result.MergedConfig == nil {
		return ""
	}
	if result.MergedConfig.RemoteUser != "" {
		return result.MergedConfig.RemoteUser
	}
	return result.MergedConfig.ContainerUser
}

// userFromContainer returns the container's effective image user: first the
// devsy.user label recorded at creation, then Docker inspect's User field.
func userFromContainer(result *Result) string {
	if userLabel := userFromContainerLabel(result); userLabel != "" {
		return userLabel
	}
	if result.ContainerDetails != nil {
		return result.ContainerDetails.Config.User
	}
	return ""
}

func userFromContainerLabel(result *Result) string {
	if result.ContainerDetails == nil || result.ContainerDetails.Config.Labels == nil {
		return ""
	}
	return result.ContainerDetails.Config.Labels[UserLabel]
}

func GetDevsyCustomizations(parsedConfig *DevContainerConfig) *DevsyCustomizations {
	if parsedConfig == nil || parsedConfig.Customizations == nil {
		return &DevsyCustomizations{}
	}

	customization := parsedConfig.Customizations["devsy"]
	if customization == nil {
		customization = parsedConfig.Customizations[pkgconfig.BinaryName]
	}
	if customization == nil {
		return &DevsyCustomizations{}
	}

	devsy := &DevsyCustomizations{}
	err := convert(customization, devsy)
	if err != nil {
		return &DevsyCustomizations{}
	}

	return devsy
}

func GetVSCodeConfiguration(mergedConfig *MergedDevContainerConfig) *VSCodeCustomizations {
	if mergedConfig.Customizations == nil || mergedConfig.Customizations["vscode"] == nil {
		return &VSCodeCustomizations{}
	}

	retVSCodeCustomizations := &VSCodeCustomizations{
		Settings:   map[string]any{},
		Extensions: nil,
	}
	for _, customization := range mergedConfig.Customizations["vscode"] {
		vsCode := &VSCodeCustomizations{}
		err := convert(customization, vsCode)
		if err != nil {
			continue
		}

		for _, extension := range vsCode.Extensions {
			if contains(retVSCodeCustomizations.Extensions, extension) {
				continue
			}

			retVSCodeCustomizations.Extensions = append(
				retVSCodeCustomizations.Extensions,
				extension,
			)
		}

		maps.Copy(retVSCodeCustomizations.Settings, vsCode.Settings)
	}

	return retVSCodeCustomizations
}

func GetJetBrainsConfiguration(mergedConfig *MergedDevContainerConfig) *JetBrainsCustomizations {
	if mergedConfig.Customizations == nil || mergedConfig.Customizations["jetbrains"] == nil {
		return &JetBrainsCustomizations{}
	}

	retJetBrainsCustomizations := &JetBrainsCustomizations{
		Plugins: nil,
	}
	for _, customization := range mergedConfig.Customizations["jetbrains"] {
		jetBrains := &JetBrainsCustomizations{}
		err := convert(customization, jetBrains)
		if err != nil {
			continue
		}

		// We ignore "backend" because IDE choice is made locally.
		// We ignore "settings" because there is no way to apply them (at least not via `remote-dev-server.sh`).

		for _, plugin := range jetBrains.Plugins {
			if contains(retJetBrainsCustomizations.Plugins, plugin) {
				continue
			}

			retJetBrainsCustomizations.Plugins = append(retJetBrainsCustomizations.Plugins, plugin)
		}
	}

	return retJetBrainsCustomizations
}

func contains(stack []string, k string) bool {
	return slices.Contains(stack, k)
}
