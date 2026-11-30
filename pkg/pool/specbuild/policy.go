package specbuild

import (
	"maps"
	"slices"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/pool/spawnpolicy"
)

func check(doc document, s spawnpolicy.Settings) (config.DevContainerConfig, error) {
	var d config.DevContainerConfig
	if err := decode(doc, &d, "config"); err != nil {
		return d, err
	}
	s.RunArgs, s.CapAdd, s.SecurityOpt = d.RunArgs, d.CapAdd, d.SecurityOpt
	s.Privileged = d.Privileged != nil && *d.Privileged
	s.Features = slices.Sorted(maps.Keys(d.Features))
	s.InitializeCommand, s.DockerComposeFile, s.Service = doc["initializeCommand"], d.DockerComposeFile, d.Service
	s.LegacyContext, s.LegacyDockerfile = d.Context, d.Dockerfile
	if d.Build != nil {
		s.BuildContext, s.BuildDockerfile = d.Build.Context, d.Build.Dockerfile
		s.BuildCacheFrom, s.BuildOptions = d.Build.CacheFrom, d.Build.Options
	}
	if d.WorkspaceMount != nil {
		s.WorkspaceMount = *d.WorkspaceMount
	}
	if err := runtimeSettings(doc, d, &s); err != nil {
		return d, err
	}
	return d, spawnpolicy.Check(s)
}

func runtimeSettings(doc document, d config.DevContainerConfig, s *spawnpolicy.Settings) error {
	s.ContainerEnv, s.RemoteEnv = d.ContainerEnv, make(map[string]string)
	for key, value := range d.RemoteEnv {
		s.RemoteEnv[key] = ""
		if value != nil {
			s.RemoteEnv[key] = *value
		}
	}
	for _, m := range d.Mounts {
		if m == nil {
			return refused("mounts")
		}
		s.Mounts = append(
			s.Mounts,
			spawnpolicy.Mount{Type: m.Type, Source: m.Source, Target: m.Target, Other: m.Other},
		)
	}
	s.AppPort = ports(doc["appPort"])
	s.ForwardPorts = ports(doc["forwardPorts"])
	return decode(doc["capDrop"], &s.CapDrop, "capDrop")
}

// These settings cannot be delivered as checked Docker inputs yet.
func supported(d config.DevContainerConfig) error {
	for _, unsupported := range []struct {
		refused bool
		field   string
	}{
		{len(d.Mounts) != 0 || d.WorkspaceMount != nil, fieldMounts},
		{len(d.RunArgs) != 0, "runArgs"},
		{len(d.Features) != 0, "features"},
		{d.Build != nil || d.Context != "" || d.Dockerfile != "", "build"},
		{len(d.ContainerEnv) != 0, fieldContainerEnv},
		{len(d.RemoteEnv) != 0, "remoteEnv"},
	} {
		if unsupported.refused {
			return refused(unsupported.field)
		}
	}
	return nil
}

const (
	fieldMounts       = "mounts"
	fieldContainerEnv = "containerEnv"
)

func ports(value any) []any {
	if value == nil {
		return nil
	}
	if list, ok := value.([]any); ok {
		return list
	}
	return []any{value}
}
