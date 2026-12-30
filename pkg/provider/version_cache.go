package provider

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/devsy-org/devsy/pkg/config"
)

var ErrVersionListUnsupported = clierr.ErrVersionListUnsupported

// ProviderVersion describes one upstream release.
type ProviderVersion struct {
	Tag         string    `json:"tag"`
	PublishedAt time.Time `json:"publishedAt"`
	Prerelease  bool      `json:"prerelease"`
	Current     bool      `json:"current"`
	Requires    string    `json:"requires,omitempty"`
	Compatible  *bool     `json:"compatible,omitempty"`
}

// ListVersionsOptions tunes the lister.
type ListVersionsOptions struct {
	UseCache          bool
	IncludePrerelease bool
}

// SplitSourceAndTag splits a canonical provider source into its base and optional @tag suffix.
func SplitSourceAndTag(canonical string) (base, tag string) {
	if before, after, ok := strings.Cut(canonical, "@"); ok {
		return before, after
	}
	return canonical, ""
}

const providerVersionCacheTTL = 6 * time.Hour

// ProviderVersionCacheEntry is one provider's cached version list.
type ProviderVersionCacheEntry struct {
	SourceHash string            `json:"sourceHash"`
	Versions   []ProviderVersion `json:"versions"`
	FetchedAt  time.Time         `json:"fetchedAt"`
}

// ProviderVersionCache maps provider names to their cached version entries.
type ProviderVersionCache map[string]ProviderVersionCacheEntry

func providerVersionCachePath() (string, error) {
	dir, err := config.DefaultPathManager().CacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "provider-versions.json"), nil
}

func LoadProviderVersionCache() (ProviderVersionCache, error) {
	path, err := providerVersionCachePath()
	if err != nil {
		return nil, err
	}
	// #nosec G304 -- path is derived from providerVersionCachePath(), which controls the directory structure.
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ProviderVersionCache{}, nil
		}
		return nil, err
	}
	cache := ProviderVersionCache{}
	if err := json.Unmarshal(data, &cache); err != nil {
		// Corrupt cache -> start fresh.
		return ProviderVersionCache{}, nil
	}
	return cache, nil
}

func SaveProviderVersionCache(c ProviderVersionCache) error {
	path, err := providerVersionCachePath()
	if err != nil {
		return err
	}
	// #nosec G301 -- cache directory should be world-readable for library use.
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	// #nosec G306 -- cache file is read-only user data, safe at 0o600.
	return os.WriteFile(path, data, 0o600)
}

func (c ProviderVersionCache) Get(name, sourceHash string) (ProviderVersionCacheEntry, bool) {
	entry, ok := c[name]
	if !ok {
		return ProviderVersionCacheEntry{}, false
	}
	if entry.SourceHash != sourceHash {
		return entry, false
	}
	if time.Since(entry.FetchedAt) > providerVersionCacheTTL {
		return entry, false
	}
	return entry, true
}

func HashProviderSource(source string) string {
	sum := sha256.Sum256([]byte(source))
	return hex.EncodeToString(sum[:])
}

func versionListSourceHash(source string) string {
	return HashProviderSource("all-releases:" + source)
}

// ListVersionsForSourceCached wraps ListVersionsForSource with cache read/write.
// providerName is used as the cache key. When opts.UseCache is true the cache is consulted;
// successful fetches always update the cache regardless.
func ListVersionsForSourceCached(
	providerName, source string,
	opts ListVersionsOptions,
) ([]ProviderVersion, error) {
	hash := versionListSourceHash(source)
	var versions []ProviderVersion
	var fresh bool
	if opts.UseCache {
		versions, fresh = loadCachedVersions(providerName, hash)
	}
	if !fresh {
		var err error
		versions, err = ListVersionsForSource(source, ListVersionsOptions{IncludePrerelease: true})
		if err != nil {
			return nil, err
		}
		storeVersionCacheEntry(providerName, hash, versions)
	}
	if !opts.IncludePrerelease {
		versions = slices.DeleteFunc(versions, func(v ProviderVersion) bool { return v.Prerelease })
	}
	return versions, nil
}

func loadCachedVersions(name, hash string) ([]ProviderVersion, bool) {
	cache, err := LoadProviderVersionCache()
	if err != nil {
		return nil, false
	}
	entry, fresh := cache.Get(name, hash)
	return entry.Versions, fresh
}

// storeVersionCacheEntry persists the given versions under the provider name.
// Errors are intentionally swallowed - cache write failure should not block the lister.
func storeVersionCacheEntry(name, sourceHash string, versions []ProviderVersion) {
	cache, err := LoadProviderVersionCache()
	if err != nil || cache == nil {
		cache = ProviderVersionCache{}
	}
	cache[name] = ProviderVersionCacheEntry{
		SourceHash: sourceHash,
		Versions:   versions,
		FetchedAt:  time.Now(),
	}
	_ = SaveProviderVersionCache(cache)
}
