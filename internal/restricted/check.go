package restricted

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

const volumeMount = "volume"

var ErrHostAccess = errors.New("dev container asks for access to the host")

var (
	allowedCapabilities = []string{"SYS_PTRACE"}
	allowedMountOptions = []string{
		"readonly", "ro", "consistency", "volume-nocopy", "nocopy", "tmpfs-size", "tmpfs-mode",
	}
	allowedSecurityOptions = []string{
		"seccomp=unconfined", "seccomp:unconfined",
		"no-new-privileges", "no-new-privileges=true", "no-new-privileges:true",
	}
)

func refuseHostAccess(setting string) error {
	return fmt.Errorf("%w: %s", ErrHostAccess, setting)
}

type Scope struct {
	WorkspaceFolder       string
	DevContainerID        string
	LimitedComposeProject string
}

func CheckConfig(substituted *config.SubstitutedConfig, scope Scope) error {
	if substituted.Raw != nil && readsHostEnvironment(substituted.Raw) {
		return refuseHostAccess("${localEnv:...} reads the host environment")
	}
	return checkSettings(substituted.Config, scope)
}

func readsHostEnvironment(value any) bool {
	data, err := json.Marshal(value)
	if err != nil {
		return true
	}
	text := strings.ToLower(string(data))
	return strings.Contains(text, "${localenv:") || strings.Contains(text, "${env:")
}

func checkSettings(conf *config.DevContainerConfig, scope Scope) error {
	if err := checkHostSettings(conf, scope); err != nil {
		return err
	}
	if err := checkRuntime(runtimeSettings{
		privileged: conf.Privileged, capAdd: conf.CapAdd, securityOpt: conf.SecurityOpt,
		mounts: conf.Mounts,
	}, scope.DevContainerID); err != nil {
		return err
	}
	if err := checkPorts(conf.AppPort); err != nil {
		return err
	}
	return checkPaths(conf, scope.WorkspaceFolder)
}

func checkHostSettings(conf *config.DevContainerConfig, scope Scope) error {
	switch {
	case len(conf.InitializeCommand) > 0:
		return refuseHostAccess("initializeCommand runs on the host")
	case len(conf.DockerComposeFile) > 0 && scope.LimitedComposeProject == "":
		return refuseHostAccess("dockerComposeFile")
	case len(conf.DockerComposeFile) == 0 && scope.LimitedComposeProject != "":
		return errors.New("remove the Compose project's limit before switching workspace runtimes")
	case len(conf.RunArgs) > 0:
		return refuseHostAccess("runArgs")
	case conf.WorkspaceMount != nil && *conf.WorkspaceMount != "":
		return refuseHostAccess("workspaceMount")
	case len(conf.Secrets) > 0:
		return refuseHostAccess("secrets are read from the host environment")
	}
	return nil
}

func checkPorts(ports []string) error {
	for _, port := range ports {
		if _, err := strconv.Atoi(port); err != nil && !strings.HasPrefix(port, "127.0.0.1:") {
			return refuseHostAccess("appPort " + port + " is published on every network interface")
		}
	}
	return nil
}

func checkPaths(conf *config.DevContainerConfig, workspaceFolder string) error {
	if conf.Build != nil && len(conf.Build.Options) > 0 {
		return refuseHostAccess("build.options")
	}
	if conf.Build != nil && len(conf.Build.CacheFrom) > 0 {
		return refuseHostAccess("build.cacheFrom")
	}
	configDir := filepath.Dir(conf.Origin)
	for setting, value := range localPaths(conf) {
		if value != "" && !insideFolder(workspaceFolder, configDir, value) {
			return refuseHostAccess(setting + " points outside the repository")
		}
	}
	return nil
}

func localPaths(conf *config.DevContainerConfig) map[string]string {
	paths := map[string]string{"dockerFile": conf.Dockerfile, "context": conf.Context}
	if conf.Build != nil {
		paths["build.dockerfile"] = conf.Build.Dockerfile
		paths["build.context"] = conf.Build.Context
	}
	for id := range conf.Features {
		if strings.HasPrefix(id, "./") || strings.HasPrefix(id, "../") {
			paths["features "+id] = id
		}
	}
	return paths
}

func insideFolder(root, dir, value string) bool {
	if !filepath.IsAbs(value) {
		value = filepath.Join(dir, value)
	}
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return false
	}
	resolved, err := filepath.EvalSymlinks(value)
	if errors.Is(err, os.ErrNotExist) {
		resolved, resolvedRoot = filepath.Clean(value), filepath.Clean(root)
	} else if err != nil {
		return false
	}
	rel, err := filepath.Rel(resolvedRoot, resolved)
	return err == nil && filepath.IsLocal(rel)
}

type runtimeSettings struct {
	privileged          *bool
	capAdd, securityOpt []string
	mounts              []*config.Mount
}

func checkRuntime(settings runtimeSettings, devContainerID string) error {
	if settings.privileged != nil && *settings.privileged {
		return refuseHostAccess("privileged")
	}
	if err := checkPrivileges(settings.capAdd, settings.securityOpt); err != nil {
		return err
	}
	for _, mount := range settings.mounts {
		if mount != nil && !isolatedMount(mount, devContainerID) {
			return refuseHostAccess("mount of " + mount.Target)
		}
	}
	return nil
}

func checkPrivileges(capAdd, securityOpt []string) error {
	for _, capability := range capAdd {
		name := strings.TrimPrefix(strings.ToUpper(capability), "CAP_")
		if !slices.Contains(allowedCapabilities, name) {
			return refuseHostAccess("capAdd " + capability)
		}
	}
	for _, option := range securityOpt {
		if !slices.Contains(allowedSecurityOptions, strings.ToLower(option)) {
			return refuseHostAccess("securityOpt " + option)
		}
	}
	return nil
}

func ownVolumeName(name, devContainerID string) bool {
	return name == "" || strings.Contains(name, "${devcontainerId}") ||
		(devContainerID != "" && strings.Contains(name, devContainerID))
}

func isolatedMount(mount *config.Mount, devContainerID string) bool {
	if mount.Type != volumeMount && mount.Type != "tmpfs" {
		return false
	}
	if strings.ContainsAny(mount.Source, `/\`) ||
		(mount.Type == volumeMount && !ownVolumeName(mount.Source, devContainerID)) {
		return false
	}
	if slices.ContainsFunc(append([]string{mount.Source, mount.Target}, mount.Other...),
		func(token string) bool { return strings.ContainsAny(token, ",\"") }) {
		return false
	}
	return !slices.ContainsFunc(mount.Other, func(option string) bool {
		key, _, _ := strings.Cut(option, "=")
		return !slices.Contains(allowedMountOptions, strings.ToLower(key))
	})
}

func CheckMerged(
	merged *config.MergedDevContainerConfig,
	metadata *config.ImageMetadataConfig,
	devContainerID string,
) error {
	if metadata != nil && readsHostEnvironment(metadata.Raw) {
		return refuseHostAccess("image metadata reads the host environment")
	}
	return checkRuntime(runtimeSettings{
		privileged: merged.Privileged, capAdd: merged.CapAdd, securityOpt: merged.SecurityOpt,
		mounts: merged.Mounts,
	}, devContainerID)
}
