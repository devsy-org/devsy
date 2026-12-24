package drivercreate

import (
	"context"
	"fmt"

	"github.com/devsy-org/devsy/pkg/driver"
	"github.com/devsy-org/devsy/pkg/driver/apple"
	"github.com/devsy-org/devsy/pkg/driver/custom"
	"github.com/devsy-org/devsy/pkg/driver/docker"
	"github.com/devsy-org/devsy/pkg/driver/external"
	"github.com/devsy-org/devsy/pkg/driver/kubernetes"
	"github.com/devsy-org/devsy/pkg/driver/microsandbox"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
)

type Bundle struct {
	Runtime driver.Driver
	Images  driver.ImageBackend
}

func New(ctx context.Context, workspaceInfo *provider2.AgentWorkspaceInfo) (*Bundle, error) {
	runtimeDriver, err := newRuntime(ctx, workspaceInfo)
	if err != nil {
		return nil, err
	}
	bundle := &Bundle{Runtime: runtimeDriver}
	if err := bundle.attachImageBackend(workspaceInfo); err != nil {
		return nil, err
	}
	return bundle, nil
}

// NewDriver retains the runtime-only constructor for existing callers.
func NewDriver(
	ctx context.Context,
	workspaceInfo *provider2.AgentWorkspaceInfo,
) (driver.Driver, error) {
	bundle, err := New(ctx, workspaceInfo)
	if err != nil {
		return nil, err
	}
	return bundle.Runtime, nil
}

func newRuntime(
	ctx context.Context,
	workspaceInfo *provider2.AgentWorkspaceInfo,
) (driver.Driver, error) {
	name := workspaceInfo.Agent.Driver
	switch name {
	case "", provider2.DockerDriver:
		return docker.NewDockerDriver(workspaceInfo)
	case provider2.CustomDriver:
		return custom.NewCustomDriver(workspaceInfo), nil
	case provider2.KubernetesDriver:
		return kubernetes.NewKubernetesDriver(workspaceInfo)
	case provider2.AppleDriver:
		return apple.NewAppleDriver(ctx, workspaceInfo)
	case provider2.MicrosandboxDriver:
		return microsandbox.NewMicrosandboxDriver(ctx, workspaceInfo)
	case provider2.ExternalDriver:
		return external.New(ctx, workspaceInfo)
	}

	return nil, fmt.Errorf(
		"unrecognized driver %q, possible values are %s, %s, %s, %s, %s or %s",
		name, provider2.DockerDriver, provider2.CustomDriver, provider2.KubernetesDriver,
		provider2.AppleDriver, provider2.MicrosandboxDriver, provider2.ExternalDriver)
}

func (b *Bundle) attachImageBackend(workspaceInfo *provider2.AgentWorkspaceInfo) error {
	switch workspaceInfo.Agent.Driver {
	case provider2.ExternalDriver:
		return b.attachExternalImageBackend(workspaceInfo)
	case provider2.MicrosandboxDriver:
		// Preserve registry inspection and defer Docker setup until a build or publish.
		inspector, ok := b.Runtime.(driver.ImageInspector)
		if !ok {
			return fmt.Errorf("microsandbox runtime %T cannot inspect images", b.Runtime)
		}
		b.Images = &microsandboxImages{ImageInspector: inspector, workspaceInfo: workspaceInfo}
	default:
		if images, ok := b.Runtime.(driver.ImageBackend); ok {
			b.Images = images
		}
	}
	return nil
}

func (b *Bundle) attachExternalImageBackend(workspaceInfo *provider2.AgentWorkspaceInfo) error {
	switch backend := workspaceInfo.Agent.External.ImageBackend; backend {
	case "", provider2.DockerDriver:
		images, err := docker.NewDockerDriver(workspaceInfo)
		if err != nil {
			return fmt.Errorf("external runtime image backend: %w", err)
		}
		b.Images = images
	case "none":
		// Image-only workspaces can opt out of host-side builds and publication.
	default:
		return fmt.Errorf("unsupported external runtime image backend %q", backend)
	}
	return nil
}
