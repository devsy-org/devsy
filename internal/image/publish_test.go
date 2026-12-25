package image

import (
	"bytes"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/extract"
	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/stream"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	testPublishRegistry = "ghcr.io"
	testPublishLatest   = "latest"
)

func TestBuildPublishReference(t *testing.T) {
	tests := []struct {
		name      string
		registry  string
		namespace string
		id        string
		version   string
		want      string
	}{
		{
			name:      "with namespace",
			registry:  testPublishRegistry,
			namespace: "devcontainers/features",
			id:        "go",
			version:   "1.0.0",
			want:      "ghcr.io/devcontainers/features/go:1.0.0",
		},
		{
			name:     "without namespace",
			registry: testPublishRegistry,
			id:       "go",
			version:  "1.0.0",
			want:     "ghcr.io/go:1.0.0",
		},
		{
			name:      "custom registry",
			registry:  "registry.example.com",
			namespace: "my-org/features",
			id:        "node",
			version:   "2.0.0",
			want:      "registry.example.com/my-org/features/node:2.0.0",
		},
		{
			name:      "latest version",
			registry:  testPublishRegistry,
			namespace: "test",
			id:        "python",
			version:   testPublishLatest,
			want:      "ghcr.io/test/python:latest",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(
				t,
				tt.want,
				buildPublishReference(tt.registry, tt.namespace, tt.id, tt.version),
			)
		})
	}
}

func TestParsePublishReference_Valid(t *testing.T) {
	ref, err := ParsePublishReference(testPublishRegistry, "devcontainers/features", "go", "1.0.0")
	require.NoError(t, err)
	assert.Equal(t, "ghcr.io/devcontainers/features/go:1.0.0", ref.String())
}

func TestParsePublishReference_Invalid(t *testing.T) {
	_, err := ParsePublishReference("", "", "INVALID REF!!!", "")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "parse publish reference")
}

func TestValidatePublishDir_NotADirectory(t *testing.T) {
	tmpFile := filepath.Join(t.TempDir(), "not-a-dir.txt")
	require.NoError(t, os.WriteFile(tmpFile, []byte("hello"), 0o600))

	err := ValidatePublishDir(tmpFile)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "target must be a directory")
}

func TestValidatePublishDir_NonexistentPath(t *testing.T) {
	err := ValidatePublishDir("/nonexistent/path/that/does/not/exist")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "stat target")
}

func writeTestPublishDir(t *testing.T) string {
	t.Helper()

	tmpDir := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "devcontainer-feature.json"),
		[]byte(`{"id": "go", "version": "1.0.0"}`),
		0o600,
	))
	// #nosec G306 -- test install script must be executable
	require.NoError(t, os.WriteFile(
		filepath.Join(tmpDir, "install.sh"),
		[]byte("#!/bin/bash\necho hello\n"),
		0o750,
	))

	return tmpDir
}

func newTestRegistry(t *testing.T) string {
	t.Helper()

	srv := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	t.Cleanup(srv.Close)

	return strings.TrimPrefix(srv.URL, "http://")
}

// pushAndFetchManifest pushes img like PushPublishImage does and returns the stored manifest.
func pushAndFetchManifest(t *testing.T, img v1.Image, refStr string) []byte {
	t.Helper()

	ref, err := name.ParseReference(refStr)
	require.NoError(t, err)
	require.NoError(t, remote.Write(ref, img))

	desc, err := remote.Get(ref)
	require.NoError(t, err)

	return desc.Manifest
}

func TestBuildPublishImage_SingleLayer(t *testing.T) {
	img, err := BuildPublishImage(publishKindFeature, writeTestPublishDir(t))
	require.NoError(t, err)
	require.NotNil(t, img)

	layers, err := img.Layers()
	require.NoError(t, err)
	assert.Len(t, layers, 1)
}

func TestBuildPublishImage_FeatureUsesDevcontainerMediaTypes(t *testing.T) {
	img, err := BuildPublishImage(publishKindFeature, writeTestPublishDir(t))
	require.NoError(t, err)

	raw := pushAndFetchManifest(t, img, newTestRegistry(t)+"/features/go:1.0.0")
	manifest, err := v1.ParseManifest(bytes.NewReader(raw))
	require.NoError(t, err)

	assert.Equal(t, types.OCIManifestSchema1, manifest.MediaType)
	assert.Equal(t, types.MediaType("application/vnd.devcontainers"), manifest.Config.MediaType)
	require.Len(t, manifest.Layers, 1)
	assert.Equal(
		t,
		types.MediaType("application/vnd.devcontainers.layer.v1+tar"),
		manifest.Layers[0].MediaType,
	)
}

func TestBuildPublishImage_TemplateManifestUnchanged(t *testing.T) {
	sourceDir := writeTestPublishDir(t)
	host := newTestRegistry(t)

	img, err := BuildPublishImage("template", sourceDir)
	require.NoError(t, err)
	got := pushAndFetchManifest(t, img, host+"/templates/go:got")

	// Reference build: the template image as built before feature media types were added.
	var buf bytes.Buffer
	require.NoError(t, extract.WriteTar(&buf, sourceDir, true))
	want, err := mutate.AppendLayers(empty.Image, stream.NewLayer(
		io.NopCloser(bytes.NewReader(buf.Bytes())),
		stream.WithMediaType(types.OCILayer),
	))
	require.NoError(t, err)

	assert.Equal(t, string(pushAndFetchManifest(t, want, host+"/templates/go:want")), string(got))

	manifest, err := v1.ParseManifest(bytes.NewReader(got))
	require.NoError(t, err)
	assert.Equal(t, types.DockerManifestSchema2, manifest.MediaType)
	assert.Equal(t, types.DockerConfigJSON, manifest.Config.MediaType)
	require.Len(t, manifest.Layers, 1)
	assert.Equal(t, types.OCILayer, manifest.Layers[0].MediaType)
}

func TestBuildPublishImage_ErrorNamesArtifactKind(t *testing.T) {
	_, err := BuildPublishImage("template", "/nonexistent/path/that/does/not/exist")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "create template archive")
}

func TestWritePublishedMetadata_IndentedWithTrailingNewline(t *testing.T) {
	var buf bytes.Buffer
	require.NoError(t, WritePublishedMetadata(&buf, map[string]string{"id": "go"}))

	assert.Equal(t, "{\n  \"id\": \"go\"\n}\n", buf.String())
}
