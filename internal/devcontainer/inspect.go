package devcontainer

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/internal/image"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	v1 "github.com/google/go-containerregistry/pkg/v1"
)

type imageInspectorWithFallback interface {
	InspectImageWithFallback(
		ctx context.Context,
		imageName string,
		fallback func() (*config.ImageDetails, error),
	) (*config.ImageDetails, error)
}

func (r *runner) inspectImage(ctx context.Context, imageName string) (*config.ImageDetails, error) {
	if r.imageBackend != nil {
		return r.imageBackend.InspectImage(ctx, imageName)
	}

	// Get target architecture from the driver
	targetArch, err := r.driver.TargetArchitecture(ctx, r.id)
	if err != nil {
		return nil, fmt.Errorf("failed to get target architecture: %w", err)
	}

	// Use architecture-specific image config retrieval
	imageConfig, _, err := image.GetImageConfigForArch(ctx, imageName, targetArch)
	if err != nil {
		return nil, fmt.Errorf(
			"failed to get image config for architecture %s: %w",
			targetArch,
			err,
		)
	}

	return imageDetailsFromConfig(imageName, imageConfig), nil
}

func (r *runner) lookupPrebuildImage(
	ctx context.Context,
	prebuildImage, targetArch string,
) (*config.ImageDetails, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	img, err := image.GetImageForArch(ctx, prebuildImage, targetArch)
	if err != nil || img == nil {
		return nil, err
	}

	details, err := r.inspectPrebuildImage(ctx, prebuildImage, img)
	if err != nil {
		return nil, fmt.Errorf("get image details: %w", err)
	}
	return details, nil
}

func (r *runner) inspectPrebuildImage(
	ctx context.Context,
	imageName string,
	img v1.Image,
) (*config.ImageDetails, error) {
	switch backend := r.imageBackend.(type) {
	case imageInspectorWithFallback:
		fallback := func() (*config.ImageDetails, error) {
			return inspectSelectedImage(ctx, imageName, img)
		}
		return backend.InspectImageWithFallback(ctx, imageName, fallback)
	case nil:
		return inspectSelectedImage(ctx, imageName, img)
	default:
		return backend.InspectImage(ctx, imageName)
	}
}

func inspectSelectedImage(
	ctx context.Context,
	imageName string,
	img v1.Image,
) (*config.ImageDetails, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	imageConfig, err := img.ConfigFile()
	if err != nil {
		return nil, fmt.Errorf("config file: %w", image.SanitizeRegistryError(err))
	}

	return imageDetailsFromConfig(imageName, imageConfig), nil
}

func imageDetailsFromConfig(imageName string, imageConfig *v1.ConfigFile) *config.ImageDetails {
	return &config.ImageDetails{
		ID: imageName,
		Config: config.ImageDetailsConfig{
			User:       imageConfig.Config.User,
			Env:        imageConfig.Config.Env,
			Labels:     imageConfig.Config.Labels,
			Entrypoint: imageConfig.Config.Entrypoint,
			Cmd:        imageConfig.Config.Cmd,
		},
	}
}

func (r *runner) getImageTag(ctx context.Context, imageID string) (string, error) {
	if r.imageBackend != nil {
		return r.imageBackend.GetImageTag(ctx, imageID)
	}

	return "", nil
}
