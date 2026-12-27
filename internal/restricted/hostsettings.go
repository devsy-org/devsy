package restricted

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

func HostSettings(conf *config.DevContainerConfig, scope Scope) []string {
	var found []string
	add := func(when bool, description string) {
		if when {
			found = append(found, description)
		}
	}
	add(len(conf.InitializeCommand) > 0,
		"run a command before the container starts: "+commandText(conf.InitializeCommand))
	add(len(conf.DockerComposeFile) > 0,
		"use Docker Compose files, which can share any folder and remove container isolation")
	add(len(conf.RunArgs) > 0,
		"pass its own arguments to Docker: "+strings.Join(conf.RunArgs, " "))
	add(conf.Build != nil && len(conf.Build.Options) > 0, "pass its own options to the image build")
	add(conf.WorkspaceMount != nil && *conf.WorkspaceMount != "",
		"choose which folder is shared with the container")
	add(len(conf.Secrets) > 0, "read secrets from your environment")
	configDir := filepath.Dir(conf.Origin)
	for _, value := range localPaths(conf) {
		if value != "" && !insideFolder(scope.WorkspaceFolder, configDir, value) {
			add(true, "build from files outside the repository")
			break
		}
	}
	return append(found, runtimeHostSettings(runtimeSettings{
		privileged: conf.Privileged, capAdd: conf.CapAdd, securityOpt: conf.SecurityOpt,
		mounts: conf.Mounts,
	}, scope.DevContainerID)...)
}

func MergedHostSettings(merged *config.MergedDevContainerConfig, devContainerID string) []string {
	return runtimeHostSettings(runtimeSettings{
		privileged: merged.Privileged, capAdd: merged.CapAdd, securityOpt: merged.SecurityOpt,
		mounts: merged.Mounts,
	}, devContainerID)
}

func runtimeHostSettings(settings runtimeSettings, devContainerID string) []string {
	var found []string
	if settings.privileged != nil && *settings.privileged {
		found = append(found, "run the container with full access to this computer (privileged)")
	}
	found = append(found, privilegeSettings(settings)...)
	for _, mount := range settings.mounts {
		if mount != nil && !isolatedMount(mount, devContainerID) {
			found = append(found, "share "+mountText(mount)+" with the container")
		}
	}
	return slices.Compact(found)
}

func privilegeSettings(settings runtimeSettings) []string {
	var found []string
	for _, capability := range settings.capAdd {
		if checkPrivileges([]string{capability}, nil) != nil {
			found = append(found, "give the container the extra system permission "+capability)
		}
	}
	for _, option := range settings.securityOpt {
		if checkPrivileges(nil, []string{option}) != nil {
			found = append(found, "change container security: "+option)
		}
	}
	return found
}

func mountText(mount *config.Mount) string {
	if mount.Source == "" {
		return "a folder mounted at " + mount.Target
	}
	return mount.Source
}

func commandText(command types.LifecycleHook) string {
	names := make([]string, 0, len(command))
	for name := range command {
		names = append(names, name)
	}
	slices.Sort(names)
	commands := make([]string, 0, len(names))
	for _, name := range names {
		commands = append(commands, strings.Join(command[name], " "))
	}
	return strings.Join(commands, "; ")
}
