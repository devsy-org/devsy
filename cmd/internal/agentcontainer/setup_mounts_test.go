//go:build !windows

package agentcontainer

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/agent/tunnel"
	"github.com/devsy-org/devsy/internal/extract"
	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
)

type mountStreamClient struct {
	tunnel.TunnelClient
	source   string
	truncate bool
	request  *tunnel.StreamMountRequest
}

func (c *mountStreamClient) StreamMount(
	_ context.Context, request *tunnel.StreamMountRequest, _ ...grpc.CallOption,
) (grpc.ServerStreamingClient[tunnel.Chunk], error) {
	c.request = request
	var content bytes.Buffer
	if err := extract.WriteTar(&content, c.source, false); err != nil {
		return nil, err
	}
	if c.truncate {
		content.Truncate(content.Len() / 2)
	}
	return &mountStream{content: content.Bytes()}, nil
}

type mountStream struct {
	grpc.ClientStream
	content []byte
}

func (s *mountStream) Recv() (*tunnel.Chunk, error) {
	if len(s.content) == 0 {
		return nil, io.EOF
	}
	chunk := &tunnel.Chunk{Content: s.content}
	s.content = nil
	return chunk, nil
}

func writeMountFile(t *testing.T, content string, elements ...string) {
	t.Helper()
	name := filepath.Join(elements...)
	require.NoError(t, os.MkdirAll(filepath.Dir(name), 0o750))
	require.NoError(t, os.WriteFile(name, []byte(content), 0o600))
}

func requireMountFile(t *testing.T, content string, elements ...string) {
	t.Helper()
	// #nosec G304 -- test-owned temporary directory.
	raw, err := os.ReadFile(filepath.Join(elements...))
	require.NoError(t, err)
	require.Equal(t, content, string(raw))
}

func requireNoStaging(t *testing.T, buildContext string) {
	t.Helper()
	staged, err := filepath.Glob(filepath.Join(buildContext, ".devsy-generated-*"))
	require.NoError(t, err)
	require.Empty(t, staged)
}

const (
	generatedFolder     = config.DevsyContextFeatureFolder
	generatedDockerfile = "Dockerfile-without-features"
)

func setupGeneratedBuildFiles(
	t *testing.T,
) (replaceGeneratedBuildFilesParams, *mountStreamClient) {
	t.Helper()
	workspace := t.TempDir()
	writeMountFile(t, "mine", workspace, "context", "main.go")
	writeMountFile(t, "old", workspace, "context", generatedFolder, generatedDockerfile)
	writeMountFile(t, "old", workspace, "context", generatedFolder, "removed-feature")
	client := &mountStreamClient{source: t.TempDir()}
	return replaceGeneratedBuildFilesParams{
		mount:        &config.Mount{Type: "bind", Source: client.source, Target: workspace},
		buildContext: filepath.Join(workspace, "context"),
		tunnelClient: client,
	}, client
}

func TestReplaceGeneratedBuildFiles(t *testing.T) {
	t.Run("replaces only the generated files", func(t *testing.T) {
		params, client := setupGeneratedBuildFiles(t)
		writeMountFile(t, "new", client.source, "context", generatedFolder, generatedDockerfile)
		writeMountFile(t, "host", client.source, "context", "main.go")

		require.NoError(t, replaceGeneratedBuildFiles(t.Context(), params))

		require.True(t, client.request.GeneratedOnly)
		require.Equal(t, params.mount.String(), client.request.Mount)
		requireMountFile(t, "new", params.buildContext, generatedFolder, generatedDockerfile)
		require.NoFileExists(
			t,
			filepath.Join(params.buildContext, generatedFolder, "removed-feature"),
		)
		requireMountFile(t, "mine", params.buildContext, "main.go")
		requireNoStaging(t, params.buildContext)
	})

	t.Run("creates a missing build context", func(t *testing.T) {
		params, client := setupGeneratedBuildFiles(t)
		params.buildContext = filepath.Join(params.mount.Target, "new", "context")
		writeMountFile(
			t,
			"new",
			client.source,
			"new",
			"context",
			generatedFolder,
			generatedDockerfile,
		)

		require.NoError(t, replaceGeneratedBuildFiles(t.Context(), params))

		requireMountFile(t, "new", params.buildContext, generatedFolder, generatedDockerfile)
	})
}

func TestReplaceGeneratedBuildFiles_KeepsFiles(t *testing.T) {
	t.Run("transfer fails", func(t *testing.T) {
		params, client := setupGeneratedBuildFiles(t)
		client.truncate = true
		writeMountFile(t, "new", client.source, "context", generatedFolder, generatedDockerfile)
		writeMountFile(t, "new", client.source, "context", generatedFolder, "feature")

		require.Error(t, replaceGeneratedBuildFiles(t.Context(), params))

		requireMountFile(t, "old", params.buildContext, generatedFolder, generatedDockerfile)
		requireMountFile(t, "old", params.buildContext, generatedFolder, "removed-feature")
		requireNoStaging(t, params.buildContext)
	})

	t.Run("nothing was generated", func(t *testing.T) {
		params, _ := setupGeneratedBuildFiles(t)
		require.NoError(t, replaceGeneratedBuildFiles(t.Context(), params))
		requireMountFile(t, "old", params.buildContext, generatedFolder, generatedDockerfile)
	})

	t.Run("mount without the build context", func(t *testing.T) {
		params, client := setupGeneratedBuildFiles(t)
		params.buildContext = t.TempDir()
		require.NoError(t, replaceGeneratedBuildFiles(t.Context(), params))
		require.Nil(t, client.request)
	})
}
