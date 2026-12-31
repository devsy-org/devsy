package config

import (
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/internal/dockerfile"
	"github.com/devsy-org/devsy/internal/flags/names"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
)

const (
	DockerfileDefaultTarget        = "dev_container_auto_added_stage_label"
	DevsyContextFeatureFolder      = pkgconfig.ConfigDirName + "-internal"
	DevsyDockerlessBuildInfoFolder = "/workspaces/.dockerless"

	// PreviousDockerlessDir is where the builder image before kaniko kept its files.
	PreviousDockerlessDir = "/.dockerless"
)

func GetDockerLabelForID(id string) []string {
	return []string{pkgconfig.DevcontainerIDLabel + "=" + id}
}

func GetIDLabels(id string, idLabels []string) []string {
	if len(idLabels) > 0 {
		return append([]string(nil), idLabels...)
	}
	return GetDockerLabelForID(id)
}

func RequireContainerLabels(container *ContainerDetails, groups ...[]string) error {
	for _, labels := range groups {
		for _, label := range labels {
			key, value, ok := strings.Cut(label, "=")
			if actual, found := container.Config.Labels[key]; !ok || !found || actual != value {
				return fmt.Errorf("workspace container does not match label %q", key)
			}
		}
	}
	return nil
}

func ValidateIDLabels(labels []string) error {
	for _, label := range labels {
		k, _, ok := strings.Cut(label, "=")
		if !ok || k == "" {
			return fmt.Errorf(
				"invalid %s %q: must be in key=value format",
				names.Flag(names.IDLabel),
				label,
			)
		}
	}
	return nil
}

type GeneratedBuildArtifact struct {
	Path   string
	SHA256 string
	// Symlink targets grant no file-read authority.
	LinkTarget string
	Directory  bool
}

type BuildInfo struct {
	GeneratedBuildContext   string                   `json:"-"`
	GeneratedBuildArtifacts []GeneratedBuildArtifact `json:"-"`

	BuiltLocally  bool
	ImageName     string
	PrebuildHash  string
	RegistryCache string
	ImageDetails  *ImageDetails
	ImageMetadata *ImageMetadataConfig
	Dockerless    *BuildInfoDockerless
	Tags          []string
}

type BuildInfoDockerless struct {
	Context    string
	Dockerfile string

	BuildArgs map[string]string
	Target    string

	User string
}

type ImageBuildInfo struct {
	User     string
	Metadata *ImageMetadataConfig

	// Either on of these will be filled as will
	Dockerfile   *dockerfile.Dockerfile
	ImageDetails *ImageDetails
}
