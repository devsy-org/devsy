package workspace

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/devsy-org/devsy/internal/agent"
	"github.com/devsy-org/devsy/internal/pool/imagebuild"
	workspace2 "github.com/devsy-org/devsy/pkg/workspace"
)

// proxyImage builds the proxy's image on the machine that runs the workspace.
func proxyImage(ctx context.Context, found workspace2.Limitable) (string, error) {
	arch, err := found.Docker.Run(ctx, nil, "version", "--format", "{{.Server.Arch}}")
	if err != nil {
		return "", err
	}
	binaries, err := agent.NewWorkspaceAgentBinaryManager(found.DownloadURL)
	if err != nil {
		return "", err
	}
	binary, err := binaries.AcquireBinary(ctx, strings.TrimSpace(string(arch)))
	if err != nil {
		return "", err
	}
	defer func() { _ = binary.Close() }()

	dir, err := os.MkdirTemp("", "devsy-limit-*")
	if err != nil {
		return "", err
	}
	defer func() { _ = os.RemoveAll(dir) }()
	path := filepath.Join(dir, "agent")
	file, err := os.OpenFile(filepath.Clean(path), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	_, err = io.Copy(file, binary)
	if err := errors.Join(err, file.Close()); err != nil {
		return "", err
	}
	builder := imagebuild.Builder{Docker: proxyDocker{found.Docker}, Dir: dir}
	if !found.Remote {
		return builder.Sidecar(ctx, path)
	}
	return remoteProxyImage(ctx, found, builder, path)
}

// remoteProxyImage sends the build context over, since Docker there cannot
// read files on this computer.
func remoteProxyImage(
	ctx context.Context,
	found workspace2.Limitable,
	builder imagebuild.Builder,
	binary string,
) (string, error) {
	archive, tag, err := builder.SidecarArchive(binary)
	if err != nil {
		return "", err
	}
	id := []string{"image", "inspect", "--format", "{{.Id}}", tag}
	if out, err := found.Docker.Run(ctx, nil, id...); err == nil {
		return strings.TrimSpace(string(out)), nil
	}
	_, err = found.Docker.Run(ctx, bytes.NewReader(archive), "build", "--quiet", "--tag", tag, "-")
	if err != nil {
		return "", fmt.Errorf("build egress sidecar image: %w", err)
	}
	out, err := found.Docker.Run(ctx, nil, id...)
	return strings.TrimSpace(string(out)), err
}
