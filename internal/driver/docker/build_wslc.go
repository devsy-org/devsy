package docker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/devsy-org/devsy/internal/devcontainer/build"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/log"
)

type wslcBuildStrategy struct {
	driver *dockerDriver
}

func (s *wslcBuildStrategy) name() string { return "wslc build" }

func (s *wslcBuildStrategy) stepKey() string { return "wslc-build" }

func (s *wslcBuildStrategy) build(
	ctx context.Context,
	writer io.Writer,
	platform string,
	options *build.BuildOptions,
) error {
	return s.buildStreamed(
		ctx,
		buildStreams{stdout: writer, stderr: writer, combined: writer},
		platform,
		options,
	)
}

func (s *wslcBuildStrategy) buildStreamed(
	ctx context.Context,
	streams buildStreams,
	platform string,
	options *build.BuildOptions,
) error {
	args, err := buildWSLCArgs(options, platform, s.driver.Docker.GetRuntime())
	if err != nil {
		return err
	}
	secretEnv, secretArgs, err := buildxSecretArgs(options.BuildSecrets)
	if err != nil {
		return err
	}
	args = append(args, secretArgs...)
	args = append(args, options.Context)

	log.Debugf("running wslc build with args: %s", driver.RedactArgs(args))
	stderrBuf := &tailBuffer{limit: maxStderrDiagnostics}
	if err := s.driver.Docker.RunWithEnv(
		ctx,
		secretEnv,
		args,
		docker.Streams{Stdout: streams.stdout, Stderr: io.MultiWriter(streams.stderr, stderrBuf)},
	); err != nil {
		if stderrBuf.Len() > 0 {
			return fmt.Errorf(
				"failed to build image: %w: %s",
				err,
				strings.TrimSpace(stderrBuf.String()),
			)
		}
		return fmt.Errorf("failed to build image: %w", err)
	}

	if !options.Push {
		return nil
	}
	for _, image := range options.Images {
		if err := s.driver.Docker.Run(
			ctx,
			[]string{"push", image},
			docker.Streams{Stdout: streams.stdout, Stderr: streams.stderr},
		); err != nil {
			return fmt.Errorf("push image %s: %w", image, err)
		}
	}
	return nil
}

func buildWSLCArgs(
	options *build.BuildOptions,
	platform string,
	runtime docker.ContainerRuntime,
) ([]string, error) {
	if platform != "" {
		if err := requireNativePlatform(platform); err != nil {
			return nil, err
		}
	}
	if len(options.Contexts) > 0 {
		return nil, errors.New("WSL containers do not support named build contexts")
	}
	if len(options.CacheTo) > 0 {
		return nil, errors.New("WSL containers do not support exporting a build cache")
	}
	if len(options.CacheFrom) > 0 {
		log.Warn("WSL containers do not support cache images, building without them")
	}

	args := []string{"build", "-f", options.Dockerfile}
	if options.NoCache {
		args = append(args, "--no-cache")
	}
	if options.Pull {
		args = append(args, "--pull")
	}
	args = appendImageTags(args, options.Images)
	args = appendBuildArgsAndContexts(args, options.BuildArgs, nil)
	args = appendLabels(args, options.Labels, runtime)
	args = appendTargetAndPlatform(args, options.Target, "")
	return append(args, options.CliOpts...), nil
}
