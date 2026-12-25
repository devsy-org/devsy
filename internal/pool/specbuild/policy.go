package specbuild

import (
	"errors"
	"io/fs"
	"maps"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/pool/spawnpolicy"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

func check(doc document, s spawnpolicy.Settings) error {
	var d config.DevContainerConfig
	if err := decode(doc, &d, "config"); err != nil {
		return err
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
		return err
	}
	return spawnpolicy.Check(s)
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

func supported(d config.DevContainerConfig, warn func(string)) error {
	if warn == nil {
		warn = func(string) {}
	}
	for _, m := range d.Mounts {
		if !sessionMount(m) {
			return refused(fieldMounts)
		}
	}
	return supportedRunArgs(d.RunArgs, warn)
}

var mountTarget = regexp.MustCompile(`^(/[A-Za-z0-9._-]+)+$`)

func sessionMount(m *config.Mount) bool {
	return m != nil && slices.Contains([]string{"", "volume", "tmpfs"}, m.Type) &&
		mountTarget.MatchString(m.Target) && path.Clean(m.Target) == m.Target
}

var ignoredRunArgs = map[string]bool{
	"--init": false, "--security-opt": true, "--hostname": true, "--memory": true, "-m": true,
	"--memory-swap": true, "--memory-reservation": true, "--cpus": true, "--pids-limit": true,
	"--shm-size": true, "--stop-signal": true,
}

func supportedRunArgs(args []string, warn func(string)) error {
	for i := 0; i < len(args); i++ {
		name, _, attached := strings.Cut(args[i], "=")
		takesValue, ok := ignoredRunArgs[name]
		if !ok {
			return refused("runArgs")
		}
		if takesValue && !attached {
			i++
		}
		if name != "--init" && name != "--security-opt" {
			warn("runArgs " + name + " is ignored; the pool sets workspace limits and options")
		}
	}
	return nil
}

func checkContained(
	req Request,
	doc document,
	s spawnpolicy.Settings,
) (config.DevContainerConfig, error) {
	var d config.DevContainerConfig
	if err := decode(doc, &d, "config"); err != nil {
		return d, err
	}
	view, err := policyView(req, doc)
	if err != nil {
		return d, err
	}
	if len(d.Mounts) != 0 {
		view["mounts"] = unnamedVolumes(d.Mounts)
	}
	return d, check(view, s)
}

func unnamedVolumes(mounts []*config.Mount) []*config.Mount {
	out := make([]*config.Mount, len(mounts))
	for i, m := range mounts {
		out[i] = m
		if m != nil && (m.Type == "volume" || m.Type == "tmpfs") {
			unnamed := *m
			unnamed.Source = ""
			out[i] = &unnamed
		}
	}
	return out
}

func policyView(req Request, doc document) (document, error) {
	view := maps.Clone(doc)
	delete(view, "workspaceMount")
	paths := buildPaths{
		source:    req.SourceDir,
		configDir: filepath.Join(req.SourceDir, filepath.Dir(req.DevcontainerPath)),
	}
	if err := paths.containFeatures(view); err != nil {
		return nil, err
	}
	for _, key := range []string{"context", "dockerFile"} {
		if err := paths.contain(view, key, key); err != nil {
			return nil, err
		}
	}
	build, ok := view["build"].(document)
	if !ok {
		return view, nil
	}
	build = maps.Clone(build)
	view["build"] = build
	for _, key := range []string{"context", "dockerfile"} {
		if err := paths.contain(build, key, "build."+key); err != nil {
			return nil, err
		}
	}
	return view, nil
}

type buildPaths struct{ source, configDir string }

func (p buildPaths) contain(from document, key, field string) error {
	value, ok := from[key].(string)
	if !ok || value == "" || path.IsAbs(value) || strings.ContainsAny(value, ":\\$") {
		return nil
	}
	if !within(p.source, filepath.Join(p.configDir, value)) {
		return &spawnpolicy.Refusal{Reason: spawnpolicy.ReasonBuild, Field: field}
	}
	from[key] = "."
	return nil
}

func (p buildPaths) containFeatures(view document) error {
	features, _ := view["features"].(document)
	for id := range features {
		if !strings.HasPrefix(id, "./") && !strings.HasPrefix(id, "../") {
			continue
		}
		dir := filepath.Join(p.configDir, id)
		manifest := filepath.Join(dir, "devcontainer-feature.json")
		if !within(p.source, dir) || !within(p.source, manifest) {
			return refused("features")
		}
	}
	return nil
}

func within(root, name string) bool {
	rel, err := filepath.Rel(root, name)
	if err != nil || !filepath.IsLocal(rel) {
		return false
	}
	resolved, err := filepath.EvalSymlinks(name)
	if errors.Is(err, fs.ErrNotExist) {
		return true
	}
	if err != nil {
		return false
	}
	rel, err = filepath.Rel(root, resolved)
	return err == nil && filepath.IsLocal(rel)
}

const (
	fieldImage        = "image"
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
