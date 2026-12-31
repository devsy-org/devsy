package cmdinternal

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/internal/devcontainer"
	"github.com/devsy-org/devsy/internal/docker"
	"github.com/devsy-org/devsy/internal/status"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
)

func TestContainerRuntimeHealthCheck(t *testing.T) {
	path := filepath.Join(t.TempDir(), "runtime-fake")
	//nolint:gosec // G306: test executable
	if err := os.WriteFile(
		path,
		[]byte("#!/bin/sh\necho 'Cannot connect to Podman' >&2\nexit 1\n"),
		0o755,
	); err != nil {
		t.Fatal(err)
	}
	info := &provider2.AgentWorkspaceInfo{}
	info.Agent.Docker.Path = path
	check := containerRuntimeHealthCheck(info)
	if check == nil || !errors.Is(check(context.Background()), docker.ErrRuntimeUnavailable) {
		t.Fatal("Docker control-plane failure must be classified as runtime unavailable")
	}
	info.Agent.Driver = provider2.KubernetesDriver
	if containerRuntimeHealthCheck(info) != nil {
		t.Fatal("non-Docker driver must not probe Docker")
	}
}

type blockingFindRunner struct{}

func (blockingFindRunner) Up(
	context.Context, devcontainer.UpOptions, time.Duration, status.Reporter,
) (*config.Result, error) {
	panic("not implemented")
}

func (blockingFindRunner) Build(context.Context, provider2.BuildOptions) (string, error) {
	panic("not implemented")
}

func (blockingFindRunner) Find(ctx context.Context) (*config.ContainerDetails, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func (blockingFindRunner) Command(context.Context, devcontainer.CommandParams) error {
	panic("not implemented")
}

func (blockingFindRunner) Stop(context.Context) error {
	panic("not implemented")
}

func (blockingFindRunner) Delete(context.Context, devcontainer.DeleteOptions) error {
	panic("not implemented")
}

func (blockingFindRunner) Logs(context.Context, io.Writer) error {
	panic("not implemented")
}

func TestStartDevContainer_FindIsBoundedByTimeout(t *testing.T) {
	original := findDevContainerTimeout
	findDevContainerTimeout = 50 * time.Millisecond
	defer func() { findDevContainerTimeout = original }()

	ctx := context.Background()

	start := time.Now()
	err := startDevContainer(ctx, &provider2.AgentWorkspaceInfo{}, blockingFindRunner{}, false)
	elapsed := time.Since(start)

	if err == nil {
		t.Fatal("startDevContainer must return an error when Find never returns on its own")
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected wrapped context.DeadlineExceeded, got %v", err)
	}
	if elapsed > time.Second {
		t.Fatalf("startDevContainer took %s, want bounded by findDevContainerTimeout", elapsed)
	}
}

type stubRunner struct {
	findResult *config.ContainerDetails
	findErr    error
	upErr      error
	commandErr error
	upOptions  *devcontainer.UpOptions
}

func (s stubRunner) Up(
	_ context.Context, options devcontainer.UpOptions, _ time.Duration, _ status.Reporter,
) (*config.Result, error) {
	if s.upOptions != nil {
		*s.upOptions = options
	}
	return nil, s.upErr
}

func TestStartDevContainerDoesNotReplayCreationOptions(t *testing.T) {
	var received devcontainer.UpOptions
	runner := stubRunner{
		findResult: &config.ContainerDetails{State: config.ContainerDetailsState{
			Status: config.ContainerStatusExited,
		}},
		upOptions: &received,
	}
	workspace := &provider2.AgentWorkspaceInfo{CLIOptions: provider2.CLIOptions{
		Recreate:              true,
		Reset:                 true,
		ExtraDevContainerPath: "/deleted/overlay.json",
	}}
	if err := startDevContainer(context.Background(), workspace, runner, false); err != nil {
		t.Fatal(err)
	}
	if !received.NoBuild || received.Recreate || received.Reset ||
		received.ExtraDevContainerPath != "" {
		t.Fatal(
			"SSH restart must resume without replaying destructive or transient creation options",
		)
	}
}

func (stubRunner) Build(context.Context, provider2.BuildOptions) (string, error) {
	panic("not implemented")
}

func (s stubRunner) Find(context.Context) (*config.ContainerDetails, error) {
	return s.findResult, s.findErr
}

func (s stubRunner) Command(context.Context, devcontainer.CommandParams) error {
	return s.commandErr
}

func (stubRunner) Stop(context.Context) error {
	panic("not implemented")
}

func (stubRunner) Delete(context.Context, devcontainer.DeleteOptions) error {
	panic("not implemented")
}

func (stubRunner) Logs(context.Context, io.Writer) error {
	panic("not implemented")
}

func TestStartDevContainer_MissingContainerStartsItAndWrapsUpError(t *testing.T) {
	upErr := errors.New("boom")
	runner := stubRunner{findResult: nil, upErr: upErr}

	err := startDevContainer(context.Background(), &provider2.AgentWorkspaceInfo{}, runner, false)

	if !errors.Is(err, upErr) {
		t.Fatalf("expected wrapped %v, got %v", upErr, err)
	}
	const wantPrefix = "start container:"
	if got := err.Error(); len(got) < len(wantPrefix) || got[:len(wantPrefix)] != wantPrefix {
		t.Fatalf("error %q does not start with %q", got, wantPrefix)
	}
}

func TestStartDevContainer_RunningContainerWithoutResultRestarts(t *testing.T) {
	upErr := errors.New("boom")
	runner := stubRunner{
		findResult: &config.ContainerDetails{
			State: config.ContainerDetailsState{Status: config.ContainerStatusRunning},
		},
		commandErr: errors.New("cat: no such file"), // hasDevContainerResult -> false
		upErr:      upErr,
	}
	workspaceConfig := &provider2.AgentWorkspaceInfo{
		Workspace: &provider2.Workspace{UID: "a"}, // legacy (non-UUID) UID
	}

	err := startDevContainer(context.Background(), workspaceConfig, runner, false)

	if !errors.Is(err, upErr) {
		t.Fatalf("expected wrapped %v, got %v", upErr, err)
	}
	const wantPrefix = "restart container after missing devcontainer result:"
	if got := err.Error(); len(got) < len(wantPrefix) || got[:len(wantPrefix)] != wantPrefix {
		t.Fatalf("error %q does not start with %q", got, wantPrefix)
	}
}

func TestStartDevContainer_RunningContainerWithResultIsNoOp(t *testing.T) {
	runner := stubRunner{
		findResult: &config.ContainerDetails{
			State: config.ContainerDetailsState{Status: config.ContainerStatusRunning},
		},
		commandErr: nil, // hasDevContainerResult -> true
		upErr:      errors.New("Up must not be called on the happy path"),
	}
	workspaceConfig := &provider2.AgentWorkspaceInfo{
		Workspace: &provider2.Workspace{UID: "a"},
	}

	if err := startDevContainer(context.Background(), workspaceConfig, runner, false); err != nil {
		t.Fatalf("startDevContainer returned unexpected error: %v", err)
	}
}

type upCountingRunner struct {
	stubRunner
	ups *int
}

func (r upCountingRunner) Up(
	ctx context.Context, options devcontainer.UpOptions, d time.Duration, rep status.Reporter,
) (*config.Result, error) {
	*r.ups++
	return r.stubRunner.Up(ctx, options, d, rep)
}

func TestStartDevContainerRequireExistingRefusesMissingContainer(t *testing.T) {
	ups := 0
	runner := upCountingRunner{stubRunner: stubRunner{}, ups: &ups}

	err := startDevContainer(context.Background(), &provider2.AgentWorkspaceInfo{}, runner, true)

	if !errors.Is(err, devcontainer.ErrRequireExistingViolated) {
		t.Fatalf("a missing container must be refused, got %v", err)
	}
	if ups != 0 {
		t.Fatal("require-existing must not reach Up when the container is missing")
	}
}

func TestStartDevContainerRequireExistingResumesWithoutRecreate(t *testing.T) {
	var received devcontainer.UpOptions
	runner := stubRunner{
		findResult: &config.ContainerDetails{State: config.ContainerDetailsState{
			Status: config.ContainerStatusExited,
		}},
		upOptions: &received,
	}

	err := startDevContainer(context.Background(), &provider2.AgentWorkspaceInfo{}, runner, true)
	if err != nil {
		t.Fatal(err)
	}
	if !received.RequireExisting || !received.NoBuild {
		t.Fatal("a resume in require-existing mode must pass RequireExisting to Up")
	}
}

func TestEnsureDevContainerRequireRunningNeverStarts(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status config.ContainerStatus
		err    error
	}{
		{name: "stopped", status: config.ContainerStatusExited, err: clierr.ErrWorkspaceNotRunning},
		{name: "missing", err: clierr.ErrWorkspaceNotRunning},
		{name: "running", status: config.ContainerStatusRunning},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var found *config.ContainerDetails
			if tc.status != "" {
				found = &config.ContainerDetails{
					State: config.ContainerDetailsState{Status: tc.status},
				}
			}
			ups := 0
			stub := stubRunner{findResult: found}
			runner := upCountingRunner{stubRunner: stub, ups: &ups}
			cmd := &ContainerTunnelCmd{RequireRunning: true}
			info := &provider2.AgentWorkspaceInfo{Workspace: &provider2.Workspace{UID: "legacy"}}

			err := cmd.ensureDevContainer(t.Context(), info, runner)

			if !errors.Is(err, tc.err) {
				t.Fatalf("got %v, want %v", err, tc.err)
			}
			if ups != 0 {
				t.Fatal("require-running must not reach Up")
			}
		})
	}
}
