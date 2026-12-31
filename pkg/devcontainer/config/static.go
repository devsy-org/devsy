package config

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	doublestar "github.com/bmatcuk/doublestar/v4"
)

var errStaticConfigRead = errors.New("cannot read devcontainer configuration inside the workspace")

func ParseStaticDevContainerJSON(folder, relativePath string) (*DevContainerConfig, error) {
	root, err := os.OpenRoot(folder)
	if err != nil {
		return nil, errors.New("cannot open workspace folder")
	}
	defer func() { _ = root.Close() }()

	path, err := selectStaticConfig(root, relativePath)
	if err != nil {
		return nil, err
	}
	loader := staticConfigLoader{root: root, seen: make(map[string]bool)}
	return loader.load(path)
}

func selectStaticConfig(root *os.Root, relativePath string) (string, error) {
	if relativePath != "" {
		if !filepath.IsLocal(relativePath) {
			return "", errors.New("config must be a relative path inside the workspace")
		}
		return filepath.Clean(relativePath), nil
	}
	if path, ok := findRootConfig(".", root.Stat); ok {
		return path, nil
	}
	matches, err := findStaticConfigs(root)
	switch {
	case err != nil:
		return "", errors.New("cannot select devcontainer configuration")
	case len(matches) == 0:
		return "", errors.New("no devcontainer configuration found")
	case len(matches) > 1:
		return "", errors.New(
			"multiple devcontainer configurations found; select one with --config",
		)
	default:
		return filepath.FromSlash(matches[0]), nil
	}
}

func findStaticConfigs(root *os.Root) ([]string, error) {
	rootFS := root.FS()
	matches := findImmediateConfigs(".", func(dir string) ([]fs.DirEntry, error) {
		return fs.ReadDir(rootFS, filepath.ToSlash(dir))
	}, root.Stat)
	if len(matches) > 0 {
		return matches, nil
	}
	return doublestar.Glob(rootFS, nestedConfigGlob)
}

type staticConfigLoader struct {
	root *os.Root
	seen map[string]bool
}

func (l staticConfigLoader) load(path string) (*DevContainerConfig, error) {
	if active, seen := l.seen[path]; seen {
		if active {
			return nil, errors.New("extends: cycle detected")
		}
		return nil, errExtendsApplied
	}
	if len(l.seen) >= maxContainedExtends {
		return nil, errors.New("extends: too many configuration files")
	}
	l.seen[path] = true
	defer func() { l.seen[path] = false }()
	cfg, err := readStaticConfig(l.root, path)
	if err != nil || cfg.Extends.IsEmpty() {
		return cfg, err
	}

	parent, err := mergeExtendsRefs(cfg.Extends, func(ref string) (*DevContainerConfig, error) {
		return l.loadParent(filepath.Dir(path), ref)
	})
	if err != nil {
		return nil, err
	}
	return mergeExtendsConfigs(parent, cfg), nil
}

func (l staticConfigLoader) loadParent(dir, ref string) (*DevContainerConfig, error) {
	if ref == "" || filepath.IsAbs(ref) || filepath.VolumeName(ref) != "" ||
		strings.Contains(ref, "${") || strings.Contains(ref, "://") || isOCIRef(ref) {
		return nil, errors.New("extends must use a static relative file path")
	}
	path := filepath.Join(dir, ref)
	if !filepath.IsLocal(path) {
		return nil, errors.New("extends must stay inside the workspace")
	}
	return l.load(path)
}

func readStaticConfig(root *os.Root, path string) (*DevContainerConfig, error) {
	info, err := root.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, errStaticConfigRead
	}
	data, err := root.ReadFile(path)
	if err != nil {
		return nil, errStaticConfigRead
	}

	normalized, err := standardizeJSONC(data)
	if err != nil {
		return nil, errors.New("invalid devcontainer configuration")
	}
	var cfg *DevContainerConfig
	if json.Unmarshal(normalized, &cfg) != nil || cfg == nil {
		return nil, errors.New("invalid devcontainer configuration")
	}
	return cfg, nil
}
