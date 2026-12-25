package devcontainer

import (
	"fmt"
	"maps"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

type RelocateOverlayOptions struct {
	Last         *config.DevContainerConfigWithPath
	Substitution *config.SubstitutionContext
	Recorded     string
	From         string
	To           string
	Rewrite      func(string) string
}

func RelocateOverlayStructure(opts RelocateOverlayOptions) (string, error) {
	if opts.Last == nil || opts.Last.Config == nil || opts.Last.Path == "" {
		return "", fmt.Errorf("the last configuration the workspace started with is not recorded")
	}
	resolved, err := resolveRecorded(opts.Last.Config, opts.Substitution, nil)
	if err != nil {
		return "", err
	}
	resolved.Origin = filepath.Join(opts.From, filepath.FromSlash(opts.Last.Path))
	if structuralSignature(resolved) != opts.Recorded {
		return "", fmt.Errorf("the recorded configuration does not match the container")
	}
	return relocatedSignature(opts)
}

func relocatedSignature(opts RelocateOverlayOptions) (string, error) {
	moved, err := resolveRecorded(opts.Last.Config, opts.Substitution, opts.Rewrite)
	if err != nil {
		return "", err
	}
	moved.Origin = filepath.Join(opts.To, filepath.FromSlash(opts.Last.Path))
	files := append([]string(nil), moved.DockerComposeFile...)
	for i, file := range files {
		declared := opts.Last.Config.DockerComposeFile[i]
		movedBySubstitution := opts.Substitution != nil &&
			strings.Contains(declared, "${localWorkspaceFolder")
		if filepath.IsAbs(file) && !movedBySubstitution {
			files[i] = opts.Rewrite(file)
		}
	}
	moved.DockerComposeFile = files
	return structuralSignature(moved), nil
}

func resolveRecorded(
	raw *config.DevContainerConfig,
	recorded *config.SubstitutionContext,
	rewrite func(string) string,
) (*config.DevContainerConfig, error) {
	if recorded == nil {
		return config.CloneDevContainerConfig(raw), nil
	}
	substitution := *recorded
	substitution.Env = maps.Clone(recorded.Env)
	if rewrite != nil {
		substitution.LocalWorkspaceFolder = rewrite(substitution.LocalWorkspaceFolder)
	}
	resolved := &config.DevContainerConfig{}
	if err := config.Substitute(&substitution, raw, resolved); err != nil {
		return nil, fmt.Errorf("resolve the recorded configuration: %w", err)
	}
	return resolved, nil
}
