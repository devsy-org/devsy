package selfupdate

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"text/template"
	"time"

	"github.com/creativeprojects/go-selfupdate"
	pkgconfig "github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"
)

const (
	linuxOS   = "linux"
	darwinOS  = "darwin"
	windowsOS = "windows"
	amd64Arch = "amd64"
	arm64Arch = "arm64"
)

type namedAsset struct {
	selfupdate.SourceAsset
	name string
}

func (a namedAsset) GetID() int64                  { return 1 }
func (a namedAsset) GetName() string               { return a.name }
func (a namedAsset) GetSize() int                  { return 1 }
func (a namedAsset) GetBrowserDownloadURL() string { return "https://example.com/" + a.name }

type namedRelease struct {
	selfupdate.SourceRelease
	names []string
}

func (namedRelease) GetID() int64              { return 1 }
func (namedRelease) GetTagName() string        { return "v9.9.9" }
func (namedRelease) GetDraft() bool            { return false }
func (namedRelease) GetPrerelease() bool       { return false }
func (namedRelease) GetPublishedAt() time.Time { return time.Time{} }
func (namedRelease) GetReleaseNotes() string   { return "" }
func (namedRelease) GetName() string           { return "v9.9.9" }
func (namedRelease) GetURL() string            { return "" }

func (r namedRelease) GetAssets() []selfupdate.SourceAsset {
	assets := make([]selfupdate.SourceAsset, 0, len(r.names))
	for _, name := range r.names {
		assets = append(assets, namedAsset{name: name})
	}
	return assets
}

type namedSource struct {
	selfupdate.Source
	names []string
}

func (s namedSource) ListReleases(
	context.Context,
	selfupdate.Repository,
) ([]selfupdate.SourceRelease, error) {
	return []selfupdate.SourceRelease{namedRelease{names: s.names}}, nil
}

func (namedSource) DownloadReleaseAsset(
	context.Context,
	*selfupdate.Release,
	int64,
) (io.ReadCloser, error) {
	return nil, io.EOF
}

type goreleaserBuild struct {
	Binary string   `yaml:"binary"`
	Goos   []string `yaml:"goos"`
	Goarch []string `yaml:"goarch"`
}

type goreleaserFile struct {
	Builds []goreleaserBuild `yaml:"builds"`
}

func builtBinaryNames(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile("../../.goreleaser.yml")
	require.NoError(t, err)

	var file goreleaserFile
	require.NoError(t, yaml.Unmarshal(data, &file))

	seen := map[string]bool{}
	var names []string
	for _, build := range file.Builds {
		tmpl, err := template.New("binary").Parse(build.Binary)
		require.NoError(t, err)
		for _, goos := range build.Goos {
			for _, goarch := range build.Goarch {
				var name strings.Builder
				values := map[string]string{"Os": goos, "Arch": goarch}
				require.NoError(t, tmpl.Execute(&name, values))
				if goos == windowsOS {
					name.WriteString(".exe")
				}
				if !seen[name.String()] {
					seen[name.String()] = true
					names = append(names, name.String())
				}
			}
		}
	}
	return names
}

func TestOnlyTheCLIIsTakenForTheCLI(t *testing.T) {
	names := builtBinaryNames(t)
	for _, name := range builtBinaryNames(t) {
		names = append(names, name+pkgconfig.CompressedAssetSuffix)
	}
	require.Contains(t, names, pkgconfig.WorkspaceAgentFileName(amd64Arch))
	require.Contains(t, names, pkgconfig.WorkspaceAgentFileName(arm64Arch))

	for _, goos := range []string{linuxOS, darwinOS, windowsOS} {
		for _, goarch := range []string{amd64Arch, arm64Arch} {
			want := pkgconfig.BinaryName + "-" + goos + "-" + goarch
			if goos == windowsOS {
				want += ".exe"
			}
			configs := map[string]selfupdate.Config{
				"released clients": {},
				"this client":      updaterConfig(nil, false, goos, goarch),
			}
			for client, config := range configs {
				for _, name := range names {
					if name == want {
						continue
					}
					config.Source = namedSource{names: []string{name, want}}
					config.OS, config.Arch = goos, goarch
					updater, err := selfupdate.NewUpdater(config)
					require.NoError(t, err)
					release, found, err := updater.DetectLatest(
						context.Background(),
						selfupdate.ParseSlug("devsy-org/devsy"),
					)
					require.NoError(t, err)
					require.True(t, found)
					assert.Equal(t, want, release.AssetName, "%s on %s/%s", client, goos, goarch)
				}
			}
		}
	}
}
