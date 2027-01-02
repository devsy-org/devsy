package fake

import (
	"context"
	"path/filepath"

	"github.com/devsy-org/devsy/runtime-sdk/runtimev1"
	"google.golang.org/grpc/codes"
)

const confinedLabel = "devsy.sh/fake-confined"

// Confine records the host socket as the workspace's only way out.
func (d *Driver) Confine(
	ctx context.Context,
	req *runtimev1.ConfineRequest,
) (*runtimev1.ConfineResponse, error) {
	if !filepath.IsAbs(req.GetHostSocket()) || req.GetPort() == 0 {
		return nil, runtimeError(codes.InvalidArgument,
			runtimev1.RuntimeErrorCode_RUNTIME_ERROR_CODE_INVALID_ARGUMENT,
			"an absolute host_socket and a port are required", false)
	}
	if err := d.setConfined(ctx, req.GetWorkspaceId(), req.GetHostSocket()); err != nil {
		return nil, err
	}
	return &runtimev1.ConfineResponse{}, nil
}

// Release removes the recorded confinement.
func (d *Driver) Release(
	ctx context.Context,
	req *runtimev1.ReleaseRequest,
) (*runtimev1.ReleaseResponse, error) {
	if err := d.setConfined(ctx, req.GetWorkspaceId(), ""); err != nil {
		return nil, err
	}
	return &runtimev1.ReleaseResponse{}, nil
}

func (d *Driver) setConfined(ctx context.Context, id, socket string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if err := validateWorkspace(ctx, id); err != nil {
		return err
	}
	container, err := d.load(id)
	if err != nil {
		return storageError()
	}
	if container == nil {
		return missingWorkspace()
	}
	if container.Config.Labels == nil {
		container.Config.Labels = map[string]string{}
	}
	if socket == "" {
		delete(container.Config.Labels, confinedLabel)
	} else {
		container.Config.Labels[confinedLabel] = socket
	}
	if err := d.save(container); err != nil {
		return storageError()
	}
	return nil
}
