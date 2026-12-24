package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

var graphPlatforms = []string{"linux", "darwin", "windows"}

type listedPackage struct {
	Dir             string
	EmbedFiles      []string
	TestEmbedFiles  []string
	XTestEmbedFiles []string
}

type packageGraph struct {
	dirs   map[string]bool
	embeds map[string]bool
}

type graphLoader struct {
	runner commandRunner
	root   string
}

func (l graphLoader) load(ctx context.Context, packages []string) (packageGraph, error) {
	graph := packageGraph{dirs: map[string]bool{}, embeds: map[string]bool{}}
	for _, goos := range graphPlatforms {
		var out, stderr bytes.Buffer
		args := []string{
			"list", "-deps", "-test",
			"-json=Dir,EmbedFiles,TestEmbedFiles,XTestEmbedFiles",
		}
		err := l.runner.Run(ctx, commandSpec{
			Name:   "go",
			Args:   append(args, packages...),
			Dir:    l.root,
			Env:    []string{"GOOS=" + goos, "CGO_ENABLED=0"},
			Stdout: &out,
			Stderr: &stderr,
		})
		if err != nil {
			return packageGraph{}, fmt.Errorf("list %s packages: %w: %s",
				goos, err, strings.TrimSpace(stderr.String()))
		}
		if err := graph.add(l.root, &out); err != nil {
			return packageGraph{}, err
		}
	}
	return graph, nil
}

func (g packageGraph) add(root string, list io.Reader) error {
	decoder := json.NewDecoder(list)
	for {
		var pkg listedPackage
		if err := decoder.Decode(&pkg); errors.Is(err, io.EOF) {
			return nil
		} else if err != nil {
			return fmt.Errorf("decode go list output: %w", err)
		}
		rel, err := filepath.Rel(root, pkg.Dir)
		if err != nil || !filepath.IsLocal(rel) {
			continue
		}
		dir := filepath.ToSlash(rel)
		g.dirs[dir] = true
		for _, files := range [][]string{pkg.EmbedFiles, pkg.TestEmbedFiles, pkg.XTestEmbedFiles} {
			for _, file := range files {
				g.embeds[path.Join(dir, file)] = true
			}
		}
	}
}

func (g packageGraph) uses(file string) bool {
	dir := path.Dir(file)
	if g.embeds[file] || g.dirs[dir] && (dir != "." || strings.HasSuffix(file, ".go")) {
		return true
	}
	owner, _, inTestdata := strings.Cut("/"+file, "/testdata/")
	return inTestdata && g.dirs[path.Clean("./"+strings.TrimPrefix(owner, "/"))]
}

func removedPackage(root, file string) bool {
	if !strings.HasSuffix(file, ".go") {
		return false
	}
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(path.Dir(file))))
	return errors.Is(err, os.ErrNotExist)
}
