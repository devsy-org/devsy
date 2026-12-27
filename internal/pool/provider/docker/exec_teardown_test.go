package docker

import (
	"context"

	hostdocker "github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/pool/provider"
	"github.com/docker/docker/api/types"
	"github.com/docker/docker/api/types/container"
	dockerclient "github.com/docker/docker/client"
)

type teardownExecClient struct {
	dockerclient.CommonAPIClient
	exec    *simExec
	onClose func() error
}

func (c teardownExecClient) ContainerExecCreate(
	ctx context.Context, id string, opts container.ExecOptions,
) (container.ExecCreateResponse, error) {
	return c.exec.ContainerExecCreate(ctx, id, opts)
}

func (c teardownExecClient) ContainerExecAttach(
	ctx context.Context, id string, opts container.ExecAttachOptions,
) (types.HijackedResponse, error) {
	return c.exec.ContainerExecAttach(ctx, id, opts)
}

func (c teardownExecClient) ContainerExecInspect(
	ctx context.Context, id string,
) (container.ExecInspect, error) {
	return c.exec.ContainerExecInspect(ctx, id)
}

func (c teardownExecClient) Close() error { return c.onClose() }

func (s *ProviderSuite) TestPoolExecKeepsConfirmedExitWhenTeardownIsCanceled() {
	spec, _ := s.startExecWorkspace()
	t := s.T()
	t.Setenv("DOCKER_CONTEXT", "")
	t.Setenv("DOCKER_HOST", "")
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	original := openExecClient
	t.Cleanup(func() { openExecClient = original })
	want := provider.ExecResult{ExitCode: 7, Stdout: []byte("finished")}
	s.d.exec = func(context.Context) (provider.ExecResult, error) { return want, nil }
	openExecClient = func(context.Context) (*hostdocker.Client, error) {
		return &hostdocker.Client{CommonAPIClient: teardownExecClient{
			exec: s.d.newExecClient(),
			onClose: func() error {
				cancel()
				return ctx.Err()
			},
		}}, nil
	}
	s.p.docker = struct {
		Runner
		StreamRunner
	}{s.d, CLI{}}
	got, err := s.p.Exec(ctx, spec.Pool, spec.Session,
		provider.ExecRequest{Argv: []string{noopCommand}, UseContextDeadline: true})
	s.Require().ErrorIs(ctx.Err(), context.Canceled)
	s.Require().NoError(err)
	s.Equal(want, got)
}
