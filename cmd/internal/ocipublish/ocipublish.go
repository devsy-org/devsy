package ocipublish

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	cliflags "github.com/devsy-org/devsy/internal/flags"
	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/devsy-org/devsy/internal/image"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/spf13/cobra"
)

// Flags holds the common CLI flags for publishing an OCI devcontainer artifact.
type Flags struct {
	Target    string
	Registry  string
	Namespace string
}

// Metadata describes the validated artifact to publish.
type Metadata struct {
	ID      string
	Version string
	// Output returns the value serialized to JSON on stdout after a successful push.
	Output func(resolvedVersion, ref string) any
}

// Spec configures a publish cobra command and its artifact-specific validation.
type Spec struct {
	Kind           string
	Short          string
	Long           string
	TargetUsage    string
	NamespaceUsage string
	SilenceErrors  bool
	SilenceUsage   bool
	Validate       func(target string) (Metadata, error)
}

// NewCmd builds a `publish` cobra command wired to Run using the given Spec.
func NewCmd(spec Spec) *cobra.Command {
	publishFlags := &Flags{}
	publishCmd := &cobra.Command{
		Use:           "publish",
		Short:         spec.Short,
		Long:          spec.Long,
		SilenceUsage:  spec.SilenceUsage,
		SilenceErrors: spec.SilenceErrors,
		RunE: func(_ *cobra.Command, _ []string) error {
			return Run(publishFlags, spec, os.Stdout)
		},
	}

	cliflags.Add(
		publishCmd,
		cliflags.String(&publishFlags.Target, names.Target, "", spec.TargetUsage),
		cliflags.String(&publishFlags.Registry, names.Registry, "ghcr.io", "Target OCI registry"),
		cliflags.String(&publishFlags.Namespace, names.Namespace, "", spec.NamespaceUsage),
	)
	_ = publishCmd.MarkFlagRequired(names.Target)

	return publishCmd
}

// Run validates the target directory, builds and pushes the OCI artifact, and
// writes the published metadata JSON to out.
func Run(f *Flags, spec Spec, out io.Writer) error {
	target, err := filepath.Abs(f.Target)
	if err != nil {
		return fmt.Errorf("resolve target path: %w", err)
	}

	if err := image.ValidatePublishDir(target); err != nil {
		return err
	}

	meta, err := spec.Validate(target)
	if err != nil {
		return err
	}

	version := image.ResolvePublishVersion(meta.Version)

	ref, err := image.ParsePublishReference(f.Registry, f.Namespace, meta.ID, version)
	if err != nil {
		return err
	}

	log.Infof("publishing %s %q to %s", spec.Kind, meta.ID, ref.String())

	img, err := image.BuildPublishImage(spec.Kind, target)
	if err != nil {
		return err
	}

	if err := image.PushPublishImage(spec.Kind, ref, img); err != nil {
		return err
	}

	return image.WritePublishedMetadata(out, meta.Output(version, ref.String()))
}
