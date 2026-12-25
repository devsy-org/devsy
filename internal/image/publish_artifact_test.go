package image

import (
	"archive/tar"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func publishTestFeature(t *testing.T, host, version, description string) name.Reference {
	t.Helper()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(
		filepath.Join(dir, "devcontainer-feature.json"),
		[]byte(`{"id":"go","version":"`+version+`","description":"`+description+`",}`),
		0o600,
	))

	ref, err := Publish(Artifact{
		Kind:      PublishKindFeature,
		Registry:  host,
		Namespace: "me/features",
		ID:        "go",
		Version:   version,
		SourceDir: dir,
	})
	require.NoError(t, err)

	return ref
}

func remoteImage(t *testing.T, refStr string) v1.Image {
	t.Helper()

	ref, err := name.ParseReference(refStr)
	require.NoError(t, err)
	img, err := remote.Image(ref)
	require.NoError(t, err)

	return img
}

func digestOf(t *testing.T, refStr string) v1.Hash {
	t.Helper()

	digest, err := remoteImage(t, refStr).Digest()
	require.NoError(t, err)

	return digest
}

func collectionVersion(t *testing.T, host string) any {
	t.Helper()

	layers, err := remoteImage(t, host+"/me/features:latest").Layers()
	require.NoError(t, err)
	content, err := layers[0].Uncompressed()
	require.NoError(t, err)
	defer func() { _ = content.Close() }()

	var collection struct {
		Features []map[string]any `json:"features"`
	}
	require.NoError(t, json.NewDecoder(content).Decode(&collection))
	require.Len(t, collection.Features, 1)

	return collection.Features[0]["version"]
}

func TestPublishWritesAnUncompressedArchive(t *testing.T) {
	img, err := BuildPublishImage(PublishKindFeature, writeTestPublishDir(t))
	require.NoError(t, err)

	layers, err := img.Layers()
	require.NoError(t, err)
	content, err := layers[0].Compressed()
	require.NoError(t, err)
	defer func() { _ = content.Close() }()

	var names []string
	reader := tar.NewReader(content)
	for {
		header, err := reader.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		names = append(names, header.Name)
	}
	assert.Contains(t, names, "install.sh")
}

func TestPublishMovesAliasTagsOnlyForward(t *testing.T) {
	host := newTestRegistry(t)
	repo := host + "/me/features/go:"

	publishTestFeature(t, host, "1.2.3", "first")
	first := digestOf(t, repo+"1.2.3")
	for _, tag := range []string{"1", "1.2", latestTag} {
		assert.Equal(t, first, digestOf(t, repo+tag), tag)
	}

	publishTestFeature(t, host, "2.0.0", "second")
	second := digestOf(t, repo+"2.0.0")
	publishTestFeature(t, host, "1.1.0", "patch of an old line")

	assert.Equal(t, second, digestOf(t, repo+"latest"))
	assert.Equal(t, first, digestOf(t, repo+"1"))
	assert.Equal(t, digestOf(t, repo+"1.1.0"), digestOf(t, repo+"1.1"))
	assert.Equal(t, "2.0.0", collectionVersion(t, host))
}

func TestPublishKeepsAnExistingVersion(t *testing.T) {
	host := newTestRegistry(t)

	publishTestFeature(t, host, "1.0.0", "first")
	first := digestOf(t, host+"/me/features/go:1.0.0")
	publishTestFeature(t, host, "1.0.0", "second")

	assert.Equal(t, first, digestOf(t, host+"/me/features/go:1.0.0"))
}

func TestPublishReplacesAVersionWithoutMetadata(t *testing.T) {
	host := newTestRegistry(t)
	ref, err := name.ParseReference(host + "/me/features/go:1.0.0")
	require.NoError(t, err)
	require.NoError(t, remote.Write(ref, empty.Image))
	old := digestOf(t, ref.String())

	publishTestFeature(t, host, "1.0.0", "repaired")

	assert.NotEqual(t, old, digestOf(t, ref.String()))
	assert.Equal(t, digestOf(t, ref.String()), digestOf(t, host+"/me/features/go:latest"))
}
