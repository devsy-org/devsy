package feature

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func pushTestFeature(t *testing.T, ref, version string) {
	t.Helper()
	body, err := json.Marshal(map[string]any{"id": "tool", "version": version, "name": "tool"})
	require.NoError(t, err)
	var buf bytes.Buffer
	writer := tar.NewWriter(&buf)
	require.NoError(t, writer.WriteHeader(&tar.Header{
		Name: config.DevContainerFeatureFileName, Mode: 0o600, Size: int64(len(body)),
	}))
	_, err = writer.Write(body)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	img, err := mutate.AppendLayers(
		mutate.ConfigMediaType(empty.Image, DEVCONTAINER_MANIFEST_MEDIATYPE),
		static.NewLayer(buf.Bytes(), types.MediaType("application/vnd.devcontainers.layer.v1+tar")),
	)
	require.NoError(t, err)
	parsed, err := name.ParseReference(ref)
	require.NoError(t, err)
	require.NoError(t, remote.Write(parsed, img))
}

func TestRefreshLockfileMovesAPinnedTagForward(t *testing.T) {
	server := httptest.NewServer(registry.New())
	t.Cleanup(server.Close)
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("TMPDIR", t.TempDir())
	host := strings.TrimPrefix(server.URL, "http://")
	first, second := host+"/features/tool:1", host+"/features/other:1"
	pushTestFeature(t, first, "1.0.0")
	pushTestFeature(t, second, "1.0.0")

	cfg := &config.DevContainerConfig{
		Origin:   filepath.Join(t.TempDir(), "devcontainer.json"),
		Features: map[string]any{first: map[string]any{}, second: map[string]any{}},
	}
	all := func(string) bool { return true }
	require.NoError(t, RefreshLockfile(context.Background(), cfg, all))

	pushTestFeature(t, first, "1.1.0")
	pushTestFeature(t, second, "1.1.0")
	require.NoError(t, RefreshLockfile(context.Background(), cfg, func(id string) bool {
		return id == first
	}))

	lock, err := ReadLockfile(LockfilePath(cfg.Origin))
	require.NoError(t, err)
	assert.Equal(t, "1.1.0", lock.Features[first].Version)
	assert.Equal(t, "1.0.0", lock.Features[second].Version)
	assert.Contains(t, lock.Features[first].Resolved, "@"+lock.Features[first].Integrity)
}
