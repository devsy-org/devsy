package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/devsy-org/devsy/internal/hash"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/moby/patternmatcher"
	"github.com/moby/patternmatcher/ignorefile"
)

// PrebuildHashParams contains all parameters needed to calculate a prebuild hash.
type PrebuildHashParams struct {
	Config            *DevContainerConfig
	Platform          string
	Architecture      string
	ContextPath       string
	DockerfilePath    string
	DockerfileContent string
	BuildInfo         *ImageBuildInfo
}

// CalculatePrebuildHash computes a deterministic hash for prebuild caching.
// The hash includes: architecture, normalized config, dockerfile content, and context files.
// The hash format is "devsy-" followed by 32 hex characters.
func CalculatePrebuildHash(params PrebuildHashParams) (string, error) {
	arch := normalizeArchitecture(params.Platform, params.Architecture)

	configJSON, err := normalizeConfigForHash(params.Config)
	if err != nil {
		return "", fmt.Errorf("failed to normalize config: %w", err)
	}

	excludes, err := readDockerignore(params.ContextPath, params.DockerfilePath)
	if err != nil {
		log.Debugf("failed to read .dockerignore: %v", err)
		return "", fmt.Errorf("failed to read dockerignore: %w", err)
	}
	for _, artifact := range BuildArtifactExcludes() {
		excludes = append(excludes, artifact+"/")
	}

	contextHash, err := hashBuildContext(params, excludes)
	if err != nil {
		log.Debugf("failed to compute context hash for %s: %v", params.ContextPath, err)
		return "", fmt.Errorf("failed to compute context hash: %w", err)
	}

	featureHash, err := hashLocalFeatures(params)
	if err != nil {
		return "", fmt.Errorf("failed to compute local feature hash: %w", err)
	}

	lockfile, err := readFeatureLockfile(params)
	if err != nil {
		return "", fmt.Errorf("failed to read feature lockfile: %w", err)
	}

	combined := arch + string(configJSON) + params.DockerfileContent +
		contextHash + featureHash + lockfile
	finalHash := pkgconfig.BinaryName + "-" + hash.String(combined)[:32]

	log.Debugf(
		"prebuild hash calculated: architecture=%s, contextHash=%s, finalHash=%s, excludeCount=%v",
		arch,
		contextHash,
		finalHash,
		len(excludes),
	)

	return finalHash, nil
}

func hashBuildContext(params PrebuildHashParams, excludes []string) (string, error) {
	if params.BuildInfo == nil || params.BuildInfo.Dockerfile == nil {
		return hash.DirectoryHash(params.ContextPath, excludes, nil)
	}

	includes := params.BuildInfo.Dockerfile.BuildContextFiles()
	if len(includes) == 0 {
		return "", nil
	}
	if !slices.ContainsFunc(includes, namesGitData) {
		excludes = append(excludes, "**/.git")
	}

	return hash.DirectoryHash(params.ContextPath, excludes, includes)
}

func namesGitData(include string) bool {
	return slices.Contains(strings.Split(include, "/"), ".git")
}

func hashLocalFeatures(params PrebuildHashParams) (string, error) {
	if params.BuildInfo == nil || params.BuildInfo.Dockerfile == nil || params.Config.Origin == "" {
		return "", nil
	}

	var combined strings.Builder
	for _, dir := range localFeatureDirs(params.Config, params.ContextPath) {
		featureHash, err := hash.DirectoryHash(dir, nil, nil)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		combined.WriteString(featureHash)
	}
	return combined.String(), nil
}

func readFeatureLockfile(params PrebuildHashParams) (string, error) {
	if params.BuildInfo == nil || params.BuildInfo.Dockerfile == nil ||
		len(params.Config.Features) == 0 {
		return "", nil
	}
	path := LockfilePath(params.Config.Origin)
	if path == "" {
		return "", nil
	}

	content, err := os.ReadFile(filepath.Clean(path))
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	return string(content), err
}

func localFeatureDirs(config *DevContainerConfig, contextPath string) []string {
	configDir := filepath.Dir(config.Origin)
	roots := []string{configDir, contextPath}
	if filepath.Base(configDir) == ".devcontainer" {
		roots = append(roots, filepath.Dir(configDir))
	}

	var dirs []string
	seen := map[string]bool{}
	pending := slices.Sorted(maps.Keys(config.Features))
	for len(pending) > 0 {
		id := pending[0]
		pending = pending[1:]
		if !strings.HasPrefix(id, "./") && !strings.HasPrefix(id, "../") {
			continue
		}
		dir := filepath.Join(configDir, filepath.FromSlash(id))
		if seen[dir] || !isInsideAny(dir, roots) {
			continue
		}
		seen[dir] = true
		dirs = append(dirs, dir)
		pending = append(pending, featureDependencies(dir)...)
	}
	return dirs
}

func featureDependencies(dir string) []string {
	feature, err := ParseDevContainerFeature(dir)
	if err != nil {
		log.Debugf("failed to read feature dependencies in %s: %v", dir, err)
		return nil
	}
	return slices.Sorted(maps.Keys(feature.DependsOn))
}

func isInsideAny(dir string, roots []string) bool {
	resolved := resolveSymlinks(dir)
	return slices.ContainsFunc(roots, func(root string) bool {
		relative, err := filepath.Rel(resolveSymlinks(root), resolved)
		return err == nil && filepath.IsLocal(relative)
	})
}

func resolveSymlinks(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return resolved
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(resolveSymlinks(parent), filepath.Base(path))
}

// normalizeArchitecture extracts architecture from platform string.
// Platform format: "linux/amd64" -> architecture: "amd64".
func normalizeArchitecture(platform, architecture string) string {
	if platform != "" {
		parts := strings.Split(platform, "/")
		if len(parts) >= 2 && parts[0] == "linux" {
			return parts[1]
		}
	}
	return architecture
}

// normalizeConfigForHash creates a config with only build-relevant fields.
// This ensures the hash only changes when build-affecting fields change.
func normalizeConfigForHash(config *DevContainerConfig) ([]byte, error) {
	if config == nil {
		return nil, fmt.Errorf("config is nil")
	}
	normalized := CloneDevContainerConfig(config)

	// Clear non-build fields
	normalized.Origin = ""
	normalized.DevContainerActions = DevContainerActions{}
	normalized.NonComposeBase = NonComposeBase{}
	normalized.DevContainerConfigBase = DevContainerConfigBase{
		Name:                        normalized.Name,
		Features:                    normalized.Features,
		OverrideFeatureInstallOrder: normalized.OverrideFeatureInstallOrder,
	}
	normalized.ImageContainer = ImageContainer{
		Image: normalized.Image,
	}
	normalized.ComposeContainer = ComposeContainer{}
	normalized.DockerfileContainer = DockerfileContainer{
		Dockerfile: normalized.Dockerfile,
		Context:    normalized.Context,
		Build:      normalized.Build,
	}

	return json.Marshal(normalized)
}

// readDockerignore reads the .dockerignore file in the context directory and
// returns the list of paths to exclude.
func readDockerignore(contextDir string, dockerfile string) ([]string, error) {
	var (
		f        *os.File
		err      error
		excludes = []string{}
	)

	dockerignorefilepath := dockerfile + ".dockerignore"
	if filepath.IsAbs(dockerignorefilepath) {
		//nolint:gosec // path is a prebuild repository file chosen by the user
		f, err = os.Open(dockerignorefilepath)
	} else {
		//nolint:gosec // path is a prebuild repository file chosen by the user
		f, err = os.Open(filepath.Join(contextDir, dockerignorefilepath))
	}
	if os.IsNotExist(err) {
		dockerignorefilepath = ".dockerignore"
		//nolint:gosec // path is a prebuild repository file chosen by the user
		f, err = os.Open(filepath.Join(contextDir, dockerignorefilepath))
		if os.IsNotExist(err) {
			return ensureDockerIgnoreAndDockerFile(excludes, dockerfile, dockerignorefilepath), nil
		} else if err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}

	defer func() { _ = f.Close() }()

	excludes, err = ignorefile.ReadAll(f)
	if err != nil {
		return nil, err
	}
	return ensureDockerIgnoreAndDockerFile(excludes, dockerfile, dockerignorefilepath), nil
}

func ensureDockerIgnoreAndDockerFile(
	excludes []string,
	dockerfile, dockerignorefilepath string,
) []string {
	_, dockerignorefile := filepath.Split(dockerignorefilepath)
	if keep, _ := patternmatcher.MatchesOrParentMatches(dockerignorefile, excludes); keep {
		excludes = append(excludes, "!"+dockerignorefile)
	}

	if keep, _ := patternmatcher.MatchesOrParentMatches(dockerfile, excludes); keep {
		excludes = append(excludes, "!"+dockerfile)
	}

	return excludes
}
