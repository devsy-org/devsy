package feature

import (
	"fmt"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/ocipublish"
	"github.com/devsy-org/devsy/internal/image"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/spf13/cobra"
)

type PublishFlags = ocipublish.Flags

func NewPublishCmd(_ *flags.GlobalFlags) *cobra.Command {
	return ocipublish.NewCmd(featurePublishSpec())
}

func featurePublishSpec() ocipublish.Spec {
	return ocipublish.Spec{
		Kind:  "feature",
		Short: "Package and push features to an OCI registry",
		Long: `Package and push features to an OCI registry.

Pass the path to a packaged feature directory (output of
'devsy feature package') or a directory containing devcontainer-feature.json.
It is pushed as an OCI artifact.`,
		TargetUsage:    "Path to packaged feature directory",
		NamespaceUsage: "Registry namespace (e.g., devcontainers/features)",
		SilenceUsage:   true,
		SilenceErrors:  true,
		Validate: func(target string) (ocipublish.Metadata, error) {
			featureCfg, err := validatePublishTarget(target)
			if err != nil {
				return ocipublish.Metadata{}, err
			}
			return ocipublish.Metadata{
				ID:      featureCfg.ID,
				Version: featureCfg.Version,
				Output: func(resolvedVersion, ref string) any {
					return publishedFeatureMetadata{
						ID:      featureCfg.ID,
						Version: resolvedVersion,
						Ref:     ref,
					}
				},
			}, nil
		},
	}
}

type publishedFeatureMetadata struct {
	ID      string `json:"id"`
	Version string `json:"version"`
	Ref     string `json:"ref"`
}

func validatePublishTarget(target string) (*config.FeatureConfig, error) {
	if err := image.ValidatePublishDir(target); err != nil {
		return nil, err
	}

	featureCfg, err := config.ParseDevContainerFeature(target)
	if err != nil {
		return nil, fmt.Errorf("parse feature metadata: %w", err)
	}

	return featureCfg, nil
}
