package provider

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestCacheRoundtrip(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEVSY_HOME", dir)

	c := ProviderVersionCache{
		"foo": ProviderVersionCacheEntry{
			SourceHash: testNameABC,
			Versions:   []ProviderVersion{{Tag: testTagV100, PublishedAt: time.Now()}},
			FetchedAt:  time.Now(),
		},
	}
	if err := SaveProviderVersionCache(c); err != nil {
		t.Fatal(err)
	}
	loaded, err := LoadProviderVersionCache()
	if err != nil {
		t.Fatal(err)
	}
	if loaded["foo"].SourceHash != testNameABC {
		t.Fatalf("roundtrip mismatch: %+v", loaded)
	}

	wantPath := filepath.Join(dir, "cache", "provider-versions.json")
	if _, err := os.Stat(wantPath); err != nil {
		t.Fatalf("expected cache file at %s (via PathManager.CacheDir()): %v", wantPath, err)
	}
}

func TestProviderVersionCachePath_UsesPathManagerCacheDir(t *testing.T) {
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	home := t.TempDir()
	t.Setenv("HOME", home)

	got, err := providerVersionCachePath()
	if err != nil {
		t.Fatal(err)
	}
	cacheDir, err := config.DefaultPathManager().CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(cacheDir, "provider-versions.json")
	if got != want {
		t.Fatalf("providerVersionCachePath() = %q, want %q (PathManager.CacheDir())", got, want)
	}
}

func TestCacheGet_FreshVsStale(t *testing.T) {
	c := ProviderVersionCache{
		"foo": ProviderVersionCacheEntry{SourceHash: testNameABC, FetchedAt: time.Now()},
		testNameBar: ProviderVersionCacheEntry{
			SourceHash: testNameABC,
			FetchedAt:  time.Now().Add(-7 * time.Hour),
		},
	}
	if _, fresh := c.Get("foo", testNameABC); !fresh {
		t.Fatal("expected fresh for foo")
	}
	if _, fresh := c.Get(testNameBar, testNameABC); fresh {
		t.Fatal("expected stale for bar (older than TTL)")
	}
	if _, fresh := c.Get("foo", "different-hash"); fresh {
		t.Fatal("source-hash mismatch must be treated as stale")
	}
}

func TestListVersionsForSourceCached_CachesResults(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEVSY_HOME", dir)

	source := "github.com/foo/bar@v1.0.0"
	hash := versionListSourceHash(source)

	cached := ProviderVersionCache{
		"myprov": {
			SourceHash: hash,
			Versions:   []ProviderVersion{{Tag: testTagV999}},
			FetchedAt:  time.Now(),
		},
	}
	if err := SaveProviderVersionCache(cached); err != nil {
		t.Fatal(err)
	}

	got, err := ListVersionsForSourceCached(
		"myprov",
		source,
		ListVersionsOptions{UseCache: true},
	)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Tag != testTagV999 {
		t.Fatalf("expected cache hit, got %+v", got)
	}
}

func TestListVersionsForSourceCached_BypassesCache(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("DEVSY_HOME", dir)

	source := "/local/path/provider.yaml"
	hash := versionListSourceHash(source)
	cached := ProviderVersionCache{
		"myprov": {
			SourceHash: hash,
			Versions:   []ProviderVersion{{Tag: testTagV999}},
			FetchedAt:  time.Now(),
		},
	}
	if err := SaveProviderVersionCache(cached); err != nil {
		t.Fatal(err)
	}

	_, err := ListVersionsForSourceCached(
		"myprov",
		source,
		ListVersionsOptions{UseCache: false},
	)
	if !errors.Is(err, ErrVersionListUnsupported) {
		t.Fatalf(
			"expected ErrVersionListUnsupported when bypassing cache for local source, got %v",
			err,
		)
	}
}

func TestListVersionsForSourceCached_RespectsPrereleaseFlag(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)

	const prerelease = "v2.0.0-rc1"
	var fetches atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fetches.Add(1)
		_ = json.NewEncoder(w).Encode(versionsManifest{Versions: []versionsManifestEntry{
			{Tag: testTagV100},
			{Tag: prerelease, Prerelease: true},
		}})
	}))
	defer server.Close()
	source := server.URL + "/provider.yaml"

	for _, tt := range []struct {
		name    string
		warmAll bool
		legacy  bool
	}{
		{name: "stable-first"},
		{name: "prereleases-first", warmAll: true},
		{name: "legacy-cache", warmAll: true, legacy: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if tt.legacy {
				require.NoError(t, SaveProviderVersionCache(ProviderVersionCache{
					tt.name: {
						SourceHash: HashProviderSource(source),
						Versions:   []ProviderVersion{{Tag: testTagV100}},
						FetchedAt:  time.Now(),
					},
				}))
			}
			before := fetches.Load()
			for _, include := range []bool{tt.warmAll, !tt.warmAll} {
				versions, err := ListVersionsForSourceCached(tt.name, source, ListVersionsOptions{
					UseCache: true, IncludePrerelease: include,
				})
				require.NoError(t, err)
				want := []ProviderVersion{{Tag: testTagV100}}
				if include {
					want = append(want, ProviderVersion{Tag: prerelease, Prerelease: true})
				}
				require.Equal(t, want, versions)
			}
			require.Equal(t, before+1, fetches.Load())
		})
	}
}

func TestHashProviderSource_Stable(t *testing.T) {
	a := HashProviderSource("github.com/foo/bar@v1.0.0")
	b := HashProviderSource("github.com/foo/bar@v1.0.0")
	if a != b || a == "" {
		t.Fatalf("hash must be stable and non-empty: %q vs %q", a, b)
	}
}
