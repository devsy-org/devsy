package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

var ErrExtendsOutside = errors.New("extends must stay inside the repository")

var ErrExtendsEnvironment = errors.New(
	"an image reference cannot use variables from this computer",
)

const maxContainedExtends = 32

func CheckExtendsContained(root, relativePath string) error {
	resolvedRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	check := extendsCheck{root: resolvedRoot, seen: map[string]bool{}}
	return check.file(filepath.Join(resolvedRoot, relativePath))
}

type extendsCheck struct {
	root string
	seen map[string]bool
}

func (c extendsCheck) file(path string) error {
	resolved, err := c.resolve(path)
	if err != nil || c.seen[resolved] {
		return err
	}
	if len(c.seen) >= maxContainedExtends {
		return fmt.Errorf("%w: too many files", ErrExtendsOutside)
	}
	c.seen[resolved] = true
	refs, err := readExtends(resolved)
	if err != nil {
		return err
	}
	return c.follow(filepath.Dir(path), refs)
}

func (c extendsCheck) resolve(path string) (string, error) {
	resolved, err := filepath.EvalSymlinks(path)
	if errors.Is(err, fs.ErrNotExist) {
		resolved = filepath.Clean(path)
	} else if err != nil {
		return "", err
	}
	if relative, err := filepath.Rel(c.root, resolved); err != nil || !filepath.IsLocal(relative) {
		return "", fmt.Errorf("%w: %s", ErrExtendsOutside, filepath.Base(path))
	}
	return resolved, nil
}

func (c extendsCheck) follow(dir string, refs ExtendsRef) error {
	for _, ref := range refs {
		if isOCIRef(ref) || filepath.IsAbs(ref) || strings.Contains(ref, "${") {
			return fmt.Errorf("%w: %q is not a relative file path", ErrExtendsOutside, ref)
		}
		if err := c.file(filepath.Join(dir, ref)); err != nil {
			return err
		}
	}
	return nil
}

func readExtends(path string) (ExtendsRef, error) {
	data, err := os.ReadFile(path) //nolint:gosec // checked to be inside the repository
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	normalized, err := standardizeJSONC(data)
	if err != nil {
		return nil, fmt.Errorf("parse jsonc: %w", err)
	}
	var conf DevContainerConfig
	if err := json.Unmarshal(normalized, &conf); err != nil {
		return nil, fmt.Errorf("parse %s: %w", filepath.Base(path), err)
	}
	return conf.Extends, nil
}
