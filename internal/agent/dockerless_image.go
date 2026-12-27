package agent

import (
	"errors"
	"fmt"
	"os"

	"github.com/google/go-containerregistry/pkg/v1/layout"
)

// saveImageConfig keeps the image config of an OCI layout and deletes the layout.
// The start command waits for the file, so it must appear complete.
func saveImageConfig(layoutPath, output string) error {
	defer func() { _ = os.RemoveAll(layoutPath) }()

	index, err := layout.ImageIndexFromPath(layoutPath)
	if err != nil {
		return fmt.Errorf("read image layout: %w", err)
	}
	manifest, err := index.IndexManifest()
	if err != nil {
		return fmt.Errorf("read image index: %w", err)
	}
	if len(manifest.Manifests) == 0 {
		return errors.New("the build wrote no image")
	}
	image, err := index.Image(manifest.Manifests[0].Digest)
	if err != nil {
		return fmt.Errorf("read image: %w", err)
	}
	rawConfig, err := image.RawConfigFile()
	if err != nil {
		return fmt.Errorf("read image config: %w", err)
	}

	temporary := output + ".tmp"
	// #nosec G306 -- the container user reads the image config
	if err := os.WriteFile(temporary, rawConfig, 0o644); err != nil {
		return fmt.Errorf("write image config: %w", err)
	}
	return os.Rename(temporary, output)
}
