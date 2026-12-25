package config

import (
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/devcontainer/jsoncdepth"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/stretchr/testify/require"
)

// hostileNesting is the size that overflowed the stack before the depth check.
const hostileNesting = 1048574

func hostileJSONC() []byte {
	return []byte(strings.Repeat("[", hostileNesting))
}

func writeFile(t *testing.T, path string, data []byte) {
	t.Helper()
	require.NoError(t, os.WriteFile(path, data, 0o600))
}

func TestNestedJSONCIsRefusedBeforeParsing(t *testing.T) {
	cases := map[string]func(t *testing.T) error{
		"devcontainer.json": func(t *testing.T) error {
			path := filepath.Join(t.TempDir(), "devcontainer.json")
			writeFile(t, path, hostileJSONC())
			_, err := ParseDevContainerJSONFile(t.Context(), path)
			return err
		},
		"devcontainer-feature.json": func(t *testing.T) error {
			dir := t.TempDir()
			writeFile(t, filepath.Join(dir, DevContainerFeatureFileName), hostileJSONC())
			_, err := ParseDevContainerFeature(dir)
			return err
		},
		"extends file": func(t *testing.T) error {
			dir := t.TempDir()
			path := filepath.Join(dir, "devcontainer.json")
			writeFile(t, path, []byte(`{"extends": "parent.json"}`))
			writeFile(t, filepath.Join(dir, "parent.json"), hostileJSONC())
			_, err := ParseDevContainerJSONFile(t.Context(), path)
			return err
		},
		"extends OCI": func(t *testing.T) error {
			srv := httptest.NewServer(registry.New())
			t.Cleanup(srv.Close)
			regHost := strings.TrimPrefix(srv.URL, "http://")
			ref := regHost + "/test/deep:latest"
			pushTestImage(t, ref, string(hostileJSONC()))
			_, err := resolveOCIExtends(t.Context(), ref, map[string]bool{})
			return err
		},
	}
	for name, run := range cases {
		t.Run(name, func(t *testing.T) {
			err := run(t)
			require.ErrorIs(t, err, jsoncdepth.ErrTooDeep)
		})
	}
}

func TestStandardizeJSONCNestingLimit(t *testing.T) {
	nested := func(depth int) []byte {
		return []byte(strings.Repeat("[", depth) + strings.Repeat("]", depth))
	}

	out, err := standardizeJSONC(nested(jsoncdepth.DefaultMaxDepth))
	require.NoError(t, err)
	require.Len(t, out, 2*jsoncdepth.DefaultMaxDepth)

	_, err = standardizeJSONC(nested(jsoncdepth.DefaultMaxDepth + 1))
	require.ErrorIs(t, err, jsoncdepth.ErrTooDeep)
}

func TestConfigWithCommentsAndTrailingCommasStillParses(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "devcontainer.json")
	writeFile(t, path, []byte(`{
		// comments and trailing commas are valid JSONC
		"name": "nested-ok",
		"extends": "parent.json",
		"customizations": {"vscode": {"settings": {"files.exclude": {"**/.git": true,}}}},
	}`))
	writeFile(t, filepath.Join(dir, "parent.json"), []byte(`{"image": "ubuntu:22.04" /* base */}`))

	cfg, err := ParseDevContainerJSONFile(t.Context(), path)
	require.NoError(t, err)
	require.Equal(t, "nested-ok", cfg.Name)
	require.Equal(t, "ubuntu:22.04", cfg.Image)
}
