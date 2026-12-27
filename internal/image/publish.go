package image

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"

	"github.com/blang/semver/v4"
	"github.com/devsy-org/devsy/internal/extract"
	"github.com/devsy-org/devsy/pkg/log"
	"github.com/google/go-containerregistry/pkg/authn"
	"github.com/google/go-containerregistry/pkg/name"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/google/go-containerregistry/pkg/v1/remote"
	"github.com/google/go-containerregistry/pkg/v1/remote/transport"
	"github.com/google/go-containerregistry/pkg/v1/static"
	"github.com/google/go-containerregistry/pkg/v1/types"
	"github.com/tailscale/hujson"
)

const (
	PublishKindFeature  = "feature"
	PublishKindTemplate = "template"

	// Media types from the devcontainers feature distribution spec.
	featureLayerMediaType    types.MediaType = "application/vnd.devcontainers.layer.v1+tar"
	featureConfigMediaType   types.MediaType = "application/vnd.devcontainers"
	collectionLayerMediaType types.MediaType = "application/vnd.devcontainers.collection.layer.v1+json"

	metadataAnnotation = "dev.containers.metadata"
	titleAnnotation    = "org.opencontainers.image.title"
	collectionFile     = "devcontainer-collection.json"
	latestTag          = "latest"
)

type Artifact struct {
	Kind      string
	Registry  string
	Namespace string
	ID        string
	Version   string
	SourceDir string
}

func ResolvePublishVersion(version string) string {
	if version == "" {
		return latestTag
	}

	return version
}

func ValidatePublishDir(target string) error {
	stat, err := os.Stat(target)
	if err != nil {
		return fmt.Errorf("stat target: %w", err)
	}

	if !stat.IsDir() {
		return fmt.Errorf("target must be a directory: %s", target)
	}

	return nil
}

func ParsePublishReference(registry, namespace, id, version string) (name.Reference, error) {
	refStr := buildPublishReference(registry, namespace, id, version)

	ref, err := name.ParseReference(refStr)
	if err != nil {
		return nil, fmt.Errorf("parse publish reference %q: %w", refStr, err)
	}

	return ref, nil
}

func buildPublishReference(registry, namespace, id, version string) string {
	if namespace != "" {
		return fmt.Sprintf("%s/%s/%s:%s", registry, namespace, id, version)
	}

	return fmt.Sprintf("%s/%s:%s", registry, id, version)
}

func BuildPublishImage(kind, sourceDir string) (v1.Image, error) {
	var buf bytes.Buffer
	if err := extract.WriteTar(&buf, sourceDir, false); err != nil {
		return nil, fmt.Errorf("create %s archive: %w", kind, err)
	}

	document, err := readArtifactDocument(kind, sourceDir)
	if err != nil {
		return nil, err
	}

	metadata, err := json.Marshal(document)
	if err != nil {
		return nil, fmt.Errorf("marshal %s metadata: %w", kind, err)
	}

	title := fmt.Sprintf("devcontainer-%s-%v.tgz", kind, document["id"])
	img, err := buildArtifactImage(buf.Bytes(), featureLayerMediaType, title)
	if err != nil {
		return nil, fmt.Errorf("build %s image: %w", kind, err)
	}

	annotated, ok := mutate.Annotations(img, map[string]string{
		metadataAnnotation: string(metadata),
	}).(v1.Image)
	if !ok {
		return nil, fmt.Errorf("build %s image: annotate manifest", kind)
	}

	return annotated, nil
}

func buildArtifactImage(content []byte, mediaType types.MediaType, title string) (v1.Image, error) {
	img, err := mutate.Append(empty.Image, mutate.Addendum{
		Layer:       static.NewLayer(content, mediaType),
		Annotations: map[string]string{titleAnnotation: title},
	})
	if err != nil {
		return nil, err
	}

	img = mutate.MediaType(img, types.OCIManifestSchema1)
	return mutate.ConfigMediaType(img, featureConfigMediaType), nil
}

func readArtifactDocument(kind, sourceDir string) (map[string]any, error) {
	path := filepath.Join(sourceDir, "devcontainer-"+kind+".json")

	data, err := os.ReadFile(filepath.Clean(path))
	if err != nil {
		return nil, fmt.Errorf("read %s metadata: %w", kind, err)
	}

	standard, err := hujson.Standardize(data)
	if err != nil {
		return nil, fmt.Errorf("parse %s metadata: %w", kind, err)
	}

	document := map[string]any{}
	if err := json.Unmarshal(standard, &document); err != nil {
		return nil, fmt.Errorf("parse %s metadata: %w", kind, err)
	}

	return document, nil
}

func Publish(artifact Artifact) (name.Reference, error) {
	version := ResolvePublishVersion(artifact.Version)

	ref, err := ParsePublishReference(
		artifact.Registry, artifact.Namespace, artifact.ID, version,
	)
	if err != nil {
		return nil, err
	}

	img, err := BuildPublishImage(artifact.Kind, artifact.SourceDir)
	if err != nil {
		return nil, err
	}

	published, err := publishedMetadata(ref)
	if err != nil {
		return nil, fmt.Errorf("check for published %s: %w", artifact.Kind, err)
	}

	if published != "" {
		log.Infof("%s %s is already published, leaving it unchanged", artifact.Kind, ref.String())
	} else if err := pushWithTags(artifact.Kind, ref, version, img); err != nil {
		return nil, err
	}

	if err := updateCollection(artifact, published); err != nil {
		log.Warnf("could not update the %s collection: %v", artifact.Kind, err)
	}

	return ref, nil
}

func publishedMetadata(ref name.Reference) (string, error) {
	img, err := remote.Image(ref, remote.WithAuthFromKeychain(authn.DefaultKeychain))
	if isNotPublished(err) {
		return "", nil
	}
	if err != nil {
		return "", SanitizeRegistryError(err)
	}

	manifest, err := img.Manifest()
	if err != nil {
		return "", err
	}

	return manifest.Annotations[metadataAnnotation], nil
}

func isNotPublished(err error) bool {
	var terr *transport.Error
	if !errors.As(err, &terr) {
		return false
	}

	return terr.StatusCode == http.StatusNotFound || terr.StatusCode == http.StatusForbidden
}

func pushWithTags(kind string, ref name.Reference, version string, img v1.Image) error {
	auth := remote.WithAuthFromKeychain(authn.DefaultKeychain)

	existing, err := remote.List(ref.Context(), auth)
	if err != nil && !isNotPublished(err) {
		return fmt.Errorf("list published %s tags: %w", kind, SanitizeRegistryError(err))
	}

	for _, tag := range aliasTags(version, existing) {
		if err := remote.Write(ref.Context().Tag(tag), img, auth); err != nil {
			return fmt.Errorf("push %s tag %s: %w", kind, tag, SanitizeRegistryError(err))
		}
	}

	if err := remote.Write(ref, img, auth); err != nil {
		return fmt.Errorf("push %s to registry: %w", kind, SanitizeRegistryError(err))
	}

	log.Infof("%s published successfully: %s", kind, ref.String())

	return nil
}

func aliasTags(version string, existing []string) []string {
	published, err := semver.Parse(version)
	if err != nil || len(published.Pre) > 0 {
		return nil
	}

	releases := releaseVersions(existing)
	lines := []struct {
		tag      string
		includes func(semver.Version) bool
	}{
		{fmt.Sprintf("%d", published.Major), func(v semver.Version) bool {
			return v.Major == published.Major
		}},
		{fmt.Sprintf("%d.%d", published.Major, published.Minor), func(v semver.Version) bool {
			return v.Major == published.Major && v.Minor == published.Minor
		}},
		{latestTag, func(semver.Version) bool { return true }},
	}

	var tags []string
	for _, line := range lines {
		newer := slices.ContainsFunc(releases, func(v semver.Version) bool {
			return line.includes(v) && v.GT(published)
		})
		if !newer {
			tags = append(tags, line.tag)
		}
	}

	return tags
}

func releaseVersions(tags []string) []semver.Version {
	var versions []semver.Version
	for _, tag := range tags {
		version, err := semver.Parse(tag)
		if err == nil && len(version.Pre) == 0 {
			versions = append(versions, version)
		}
	}

	return versions
}

func WritePublishedMetadata(w io.Writer, metadata any) error {
	metadataJSON, err := json.MarshalIndent(metadata, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal published metadata: %w", err)
	}

	_, _ = w.Write(metadataJSON)
	_, _ = io.WriteString(w, "\n")

	return nil
}
