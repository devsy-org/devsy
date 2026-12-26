package image

import (
	"encoding/json"
	"fmt"

	"github.com/blang/semver/v4"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/remote"
)

func updateCollection(artifact Artifact, published string) error {
	if artifact.Namespace == "" {
		return nil
	}

	entry, err := collectionEntry(artifact, published)
	if err != nil {
		return err
	}

	ref, err := name.ParseReference(
		fmt.Sprintf("%s/%s:%s", artifact.Registry, artifact.Namespace, latestTag),
	)
	if err != nil {
		return err
	}

	collection, err := fetchCollectionDocument(ref)
	if err != nil {
		return err
	}

	key := artifact.Kind + "s"
	collection[key] = upsertEntry(collection[key], entry)
	collection["sourceInformation"] = map[string]any{"source": "devsy"}

	data, err := json.MarshalIndent(collection, "", "    ")
	if err != nil {
		return err
	}

	img, err := buildArtifactImage(data, collectionLayerMediaType, collectionFile)
	if err != nil {
		return err
	}

	return remote.Write(ref, img, remote.WithAuthFromKeychain(authn.DefaultKeychain))
}

func collectionEntry(artifact Artifact, published string) (map[string]any, error) {
	if published == "" {
		return readArtifactDocument(artifact.Kind, artifact.SourceDir)
	}

	entry := map[string]any{}
	if err := json.Unmarshal([]byte(published), &entry); err != nil {
		return nil, fmt.Errorf("parse published metadata: %w", err)
	}

	return entry, nil
}

func fetchCollectionDocument(ref name.Reference) (map[string]any, error) {
	img, err := remote.Image(ref, remote.WithAuthFromKeychain(authn.DefaultKeychain))
	if isNotPublished(err) {
		return map[string]any{}, nil
	}
	if err != nil {
		return nil, SanitizeRegistryError(err)
	}

	layer, err := collectionLayer(img)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ref.String(), err)
	}

	content, err := layer.Uncompressed()
	if err != nil {
		return nil, err
	}
	defer func() { _ = content.Close() }()

	collection := map[string]any{}
	if err := json.NewDecoder(content).Decode(&collection); err != nil {
		return nil, fmt.Errorf("parse collection: %w", err)
	}

	return collection, nil
}

func collectionLayer(img v1.Image) (v1.Layer, error) {
	layers, err := img.Layers()
	if err != nil {
		return nil, err
	}

	for _, layer := range layers {
		mediaType, err := layer.MediaType()
		if err != nil {
			return nil, err
		}
		if mediaType == collectionLayerMediaType {
			return layer, nil
		}
	}

	return nil, fmt.Errorf("not a devcontainer collection")
}

func upsertEntry(current any, entry map[string]any) []any {
	entries, _ := current.([]any)

	for i, item := range entries {
		existing, ok := item.(map[string]any)
		if !ok || existing["id"] != entry["id"] {
			continue
		}
		if !isOlderVersion(entry["version"], existing["version"]) {
			entries[i] = entry
		}
		return entries
	}

	return append(entries, entry)
}

func isOlderVersion(candidate, current any) bool {
	left, leftErr := semver.Parse(fmt.Sprint(candidate))
	right, rightErr := semver.Parse(fmt.Sprint(current))

	return leftErr == nil && rightErr == nil && left.LT(right)
}
