package docker

import (
	"context"
	"fmt"
	"strings"

	"github.com/devsy-org/devsy/internal/image"
	"github.com/devsy-org/devsy/pkg/command"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
)

var imageNotFoundMarkers = []string{
	"no such image",
	"no such object",
	"object not found",
	"image not known",
	"manifest unknown",
	"name unknown",
	"repository name not known to registry",
}

func (r *DockerHelper) GetImageTag(ctx context.Context, imageID string) (string, error) {
	if r.IsWSLC() {
		details := []struct{ RepoTags []string }{}
		if err := r.Inspect(ctx, []string{imageID}, "image", &details); err != nil {
			return "", fmt.Errorf("inspect image: %w", err)
		}
		if len(details) == 0 || len(details[0].RepoTags) == 0 {
			return "", nil
		}
		return tagOfReference(details[0].RepoTags[0]), nil
	}

	args := []string{
		"inspect",
		"--type",
		"image",
		"--format",
		"{{if .RepoTags}}{{index .RepoTags 0}}{{end}}",
	}
	args = append(args, imageID)
	cmd := r.buildCmd(ctx, args...)
	out, err := command.Output(cmd, command.IncludeFailureStdout)
	if err != nil {
		return "", fmt.Errorf(
			"inspect image: %w",
			err,
		)
	}

	return tagOfReference(strings.TrimSpace(string(out))), nil
}

func tagOfReference(repoTag string) string {
	lastSegment := repoTag[strings.LastIndex(repoTag, "/")+1:]
	lastSegment, _, _ = strings.Cut(lastSegment, "@")
	_, tag, found := strings.Cut(lastSegment, ":")
	if !found {
		return ""
	}
	return tag
}

func (r *DockerHelper) InspectImage(
	ctx context.Context,
	imageName string,
	tryRemote bool,
) (*config.ImageDetails, error) {
	if !tryRemote {
		return r.InspectImageWithFallback(ctx, imageName, nil)
	}
	return r.InspectImageWithFallback(ctx, imageName, func() (*config.ImageDetails, error) {
		return inspectImageRemote(ctx, imageName)
	})
}

func (r *DockerHelper) InspectImageWithFallback(
	ctx context.Context,
	imageName string,
	fallback func() (*config.ImageDetails, error),
) (*config.ImageDetails, error) {
	imageDetails := []*config.ImageDetails{}
	err := r.Inspect(ctx, []string{imageName}, "image", &imageDetails)
	if err == nil {
		if len(imageDetails) == 0 {
			return nil, fmt.Errorf("%s: %w", imageName, ErrImageNotFound)
		}
		return imageDetails[0], nil
	}

	if fallback == nil {
		return nil, classifyImageError(imageName, err)
	}

	return fallback()
}

func inspectImageRemote(
	ctx context.Context,
	imageName string,
) (*config.ImageDetails, error) {
	imageConfig, _, err := image.GetImageConfig(ctx, imageName)
	if err != nil {
		if isImageNotFoundError(err) {
			return nil, fmt.Errorf("%s: %w", imageName, ErrImageNotFound)
		}
		return nil, fmt.Errorf("get image config remotely: %w", err)
	}

	return &config.ImageDetails{
		ID: imageName,
		Config: config.ImageDetailsConfig{
			User:       imageConfig.Config.User,
			Env:        imageConfig.Config.Env,
			Labels:     imageConfig.Config.Labels,
			Entrypoint: imageConfig.Config.Entrypoint,
			Cmd:        imageConfig.Config.Cmd,
		},
	}, nil
}

func isImageNotFoundError(err error) bool {
	return command.MatchErrorOutput(err, imageNotFoundMessage)
}

func imageNotFoundMessage(message string) bool {
	msg := strings.ToLower(message)
	for _, marker := range imageNotFoundMarkers {
		if strings.Contains(msg, marker) {
			return true
		}
	}
	return false
}

func classifyImageError(imageName string, err error) error {
	if isImageNotFoundError(err) {
		return fmt.Errorf("%s: %w", imageName, ErrImageNotFound)
	}
	return err
}
