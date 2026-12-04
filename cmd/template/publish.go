package template

import (
	"fmt"
	"os"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/internal/ocipublish"
	"github.com/devsy-org/devsy/pkg/image"
	"github.com/spf13/cobra"
)

type PublishFlags = ocipublish.Flags

func NewPublishCmd(_ *flags.GlobalFlags) *cobra.Command {
	return ocipublish.NewCmd(templatePublishSpec())
}

func runPublish(f *PublishFlags) error {
	return ocipublish.Run(f, templatePublishSpec(), os.Stdout)
}

func templatePublishSpec() ocipublish.Spec {
	return ocipublish.Spec{
		Kind:           "template",
		Short:          "Package and push templates to an OCI registry",
		TargetUsage:    "Path to template source directory",
		NamespaceUsage: "Registry namespace (e.g., devcontainers/templates)",
		Validate: func(target string) (ocipublish.Metadata, error) {
			metadata, err := validatePublishTarget(target)
			if err != nil {
				return ocipublish.Metadata{}, err
			}
			return ocipublish.Metadata{
				ID:      metadata.ID,
				Version: metadata.Version,
				Output: func(_, _ string) any {
					return metadata
				},
			}, nil
		},
	}
}

func validatePublishTarget(target string) (*TemplateMetadata, error) {
	if err := image.ValidatePublishDir(target); err != nil {
		return nil, err
	}

	metadata, err := readTemplateMetadata(target)
	if err != nil {
		return nil, err
	}

	if metadata.ID == "" {
		return nil, fmt.Errorf("template metadata missing required 'id' field")
	}

	return metadata, nil
}
