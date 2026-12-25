package devcontainer

import (
	"fmt"
	"path/filepath"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

type RelocateOverlayOptions struct {
	Last     *config.DevContainerConfigWithPath
	Recorded string
	From     string
	To       string
	Rewrite  func(string) string
}

func RelocateOverlayStructure(opts RelocateOverlayOptions) (string, error) {
	if opts.Last == nil || opts.Last.Config == nil || opts.Last.Path == "" {
		return "", fmt.Errorf("the last configuration the workspace started with is not recorded")
	}
	moved := config.CloneDevContainerConfig(opts.Last.Config)
	moved.Origin = filepath.Join(opts.From, filepath.FromSlash(opts.Last.Path))
	if structuralSignature(moved) != opts.Recorded {
		return "", fmt.Errorf("the recorded configuration does not match the container")
	}
	moved.Origin = filepath.Join(opts.To, filepath.FromSlash(opts.Last.Path))
	files := append([]string(nil), moved.DockerComposeFile...)
	for i, file := range files {
		if filepath.IsAbs(file) {
			files[i] = opts.Rewrite(file)
		}
	}
	moved.DockerComposeFile = files
	return structuralSignature(moved), nil
}
