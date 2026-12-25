package provider

import (
	"fmt"
	"strings"

	"github.com/blang/semver/v4"
	"github.com/devsy-org/devsy/internal/clierr"
)

type ProviderRequirements struct {
	Devsy string `json:"devsy,omitempty"`
}

func (r *ProviderRequirements) DevsyRange() string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Devsy)
}

func validateRequirements(requires *ProviderRequirements) error {
	if requires.DevsyRange() == "" {
		return nil
	}
	if _, err := semver.ParseRange(requires.Devsy); err != nil {
		return fmt.Errorf(
			"requires.devsy %q is not a version range such as \">=1.34.0\": %w",
			requires.Devsy, err,
		)
	}
	return nil
}

func SatisfiesDevsyRange(versionRange, devsyVersion string) (bool, error) {
	versionRange = strings.TrimSpace(versionRange)
	if versionRange == "" {
		return true, nil
	}
	matches, err := semver.ParseRange(versionRange)
	if err != nil {
		return false, err
	}
	running, parseErr := semver.Parse(strings.TrimPrefix(devsyVersion, "v"))
	if parseErr != nil {
		return true, nil //nolint:nilerr // a build without a readable version is not held back
	}
	running.Pre = nil
	running.Build = nil
	if running.Major == 0 && running.Minor == 0 && running.Patch == 0 {
		return true, nil
	}
	return matches(running), nil
}

func CheckCompatibility(providerConfig *ProviderConfig, devsyVersion string) error {
	if providerConfig == nil {
		return nil
	}
	versionRange := providerConfig.Requires.DevsyRange()
	ok, err := SatisfiesDevsyRange(versionRange, devsyVersion)
	if err != nil {
		return fmt.Errorf("requires.devsy %q: %w", versionRange, err)
	}
	if ok {
		return nil
	}
	return clierr.NewProviderIncompatible(
		providerConfig.Name,
		providerConfig.Version,
		versionRange,
		strings.TrimPrefix(devsyVersion, "v"),
	)
}

type VersionRequirement func(providerVersion string) string

func MarkCompatibility(
	versions []ProviderVersion,
	requirement VersionRequirement,
	devsyVersion string,
) []ProviderVersion {
	if requirement == nil {
		return versions
	}
	for i := range versions {
		versionRange := requirement(versions[i].Tag)
		if versionRange == "" {
			continue
		}
		ok, err := SatisfiesDevsyRange(versionRange, devsyVersion)
		if err != nil {
			continue
		}
		versions[i].Requires = versionRange
		versions[i].Compatible = &ok
	}
	return versions
}

func (v ProviderVersion) Incompatible() bool {
	return v.Compatible != nil && !*v.Compatible
}
