package workspace

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	fallbackRepository = "example/devsy-provider-sample"
	fallbackSource     = "github.com/" + fallbackRepository
	fallbackNewest     = "v2.0.0"
	fallbackMiddle     = "v1.6.0"
	fallbackOldest     = "v1.5.1"
)

type fallbackReleases struct {
	requires map[string]string
	latest   string
	resolved []string
	hidden   map[string]bool
}

func (f *fallbackReleases) resolver(devsyVersion string) compatibleResolver {
	return compatibleResolver{
		resolve:      f.resolve,
		listVersions: f.list,
		devsyVersion: func() string { return devsyVersion },
	}
}

func (f *fallbackReleases) resolve(
	_ context.Context,
	source string,
) ([]byte, *provider.ProviderSource, error) {
	f.resolved = append(f.resolved, source)
	_, tag := provider.SplitSourceAndTag(source)
	if tag == "" {
		tag = f.latest
	}
	versionRange, ok := f.requires[tag]
	if !ok {
		return nil, nil, errors.New("no such release")
	}
	manifest := fmt.Sprintf("name: sample\nversion: %s\nexec:\n  command: echo\n", tag)
	if versionRange != "" {
		manifest += fmt.Sprintf("requires:\n  devsy: %q\n", versionRange)
	}
	return []byte(manifest), &provider.ProviderSource{
		Raw:         source,
		Github:      fallbackRepository,
		ResolvedRef: tag,
	}, nil
}

func (f *fallbackReleases) list(string) ([]provider.ProviderVersion, error) {
	versions := []provider.ProviderVersion{}
	for _, tag := range []string{fallbackNewest, fallbackMiddle, fallbackOldest} {
		if !f.hidden[tag] {
			versions = append(versions, provider.ProviderVersion{Tag: tag})
		}
	}
	return versions, nil
}

func newFallbackReleases() *fallbackReleases {
	return &fallbackReleases{
		latest: fallbackNewest,
		requires: map[string]string{
			fallbackNewest: ">=2.0.0",
			fallbackMiddle: ">=1.34.0",
			fallbackOldest: "",
		},
		hidden: map[string]bool{},
	}
}

func TestUnpinnedSourceFallsBackToNewestVersionThatFits(t *testing.T) {
	releases := newFallbackReleases()

	raw, source, err := releases.resolver("v1.34.2").run(context.Background(), fallbackSource)

	require.NoError(t, err)
	assert.Contains(t, string(raw), "version: "+fallbackMiddle)
	assert.Equal(t, fallbackMiddle, source.ResolvedRef)
	assert.Equal(t, fallbackSource, source.Raw, "the provider must keep following new releases")
}

func TestUnpinnedSourceSkipsEveryVersionThatDoesNotFit(t *testing.T) {
	releases := newFallbackReleases()

	_, source, err := releases.resolver("v1.33.0").run(context.Background(), fallbackSource)

	require.NoError(t, err)
	assert.Equal(t, fallbackOldest, source.ResolvedRef)
}

func TestPinnedSourceIsNeverMoved(t *testing.T) {
	releases := newFallbackReleases()
	pinned := fallbackSource + "@" + fallbackNewest

	raw, source, err := releases.resolver("v1.33.0").run(context.Background(), pinned)

	require.NoError(t, err)
	assert.Contains(t, string(raw), "version: "+fallbackNewest)
	assert.Equal(t, pinned, source.Raw)
	assert.Equal(t, []string{pinned}, releases.resolved)
}

func TestLatestThatFitsIsUsedWithoutLookingFurther(t *testing.T) {
	releases := newFallbackReleases()

	_, source, err := releases.resolver("v2.1.0").run(context.Background(), fallbackSource)

	require.NoError(t, err)
	assert.Equal(t, fallbackNewest, source.ResolvedRef)
	assert.Equal(t, []string{fallbackSource}, releases.resolved)
}

func TestNoVersionFitsKeepsTheLatestSoTheErrorNamesIt(t *testing.T) {
	releases := newFallbackReleases()
	releases.requires[fallbackOldest] = ">=1.20.0"

	raw, _, err := releases.resolver("v1.10.0").run(context.Background(), fallbackSource)

	require.NoError(t, err)
	assert.Contains(t, string(raw), "version: "+fallbackNewest)
}

func TestFallbackSkipsAReleaseWithAnInvalidManifest(t *testing.T) {
	releases := newFallbackReleases()
	releases.requires[fallbackMiddle] = "not-a-range"

	_, source, err := releases.resolver("v1.34.2").run(context.Background(), fallbackSource)

	require.NoError(t, err)
	assert.Equal(t, fallbackOldest, source.ResolvedRef)
}
