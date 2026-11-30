package template

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/tailscale/hujson"
)

const (
	goFeature    = "ghcr.io/devcontainers/features/go:1"
	ubuntuConfig = `{"image":"ubuntu"}`
	ubuntuImage  = "ubuntu"
	imageKey     = "image"
	featuresKey  = "features"
)

type mergeCase struct {
	name     string
	input    string
	features []string
	want     map[string]any
}

func featureSet(ids ...string) map[string]any {
	set := map[string]any{}
	for _, id := range ids {
		set[id] = map[string]any{}
	}
	return set
}

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Clean(path))
	require.NoError(t, err)
	return data
}

func readTestConfig(t *testing.T, path string) map[string]any {
	t.Helper()
	var config map[string]any
	require.NoError(t, json.Unmarshal(readTestFile(t, path), &config))
	return config
}

func mergeIntoMissingFeaturesCases() []mergeCase {
	return []mergeCase{
		{
			name:     "adds a features key",
			input:    ubuntuConfig,
			features: []string{"a", "b"},
			want:     map[string]any{imageKey: ubuntuImage, featuresKey: featureSet("a", "b")},
		},
		{
			name:     "writes an empty features object for an empty list",
			input:    ubuntuConfig,
			features: nil,
			want:     map[string]any{imageKey: ubuntuImage, featuresKey: featureSet()},
		},
		{
			name:     "replaces a features value that is not an object",
			input:    `{"features":["x"]}`,
			features: []string{"a"},
			want:     map[string]any{featuresKey: featureSet("a")},
		},
		{
			name:     "collapses duplicate ids",
			input:    `{}`,
			features: []string{"a", "a"},
			want:     map[string]any{featuresKey: featureSet("a")},
		},
		{
			name:     "accepts comments and trailing commas",
			input:    "{\n\t// base image\n\t\"image\": \"ubuntu\",\n}",
			features: []string{"a"},
			want:     map[string]any{imageKey: ubuntuImage, featuresKey: featureSet("a")},
		},
	}
}

func mergeIntoExistingFeaturesCases() []mergeCase {
	withOptions := map[string]any{"version": "1"}
	return []mergeCase{
		{
			name:     "keeps existing features",
			input:    `{"features":{"x":{"version":"1"}}}`,
			features: []string{"a"},
			want: map[string]any{
				featuresKey: map[string]any{"x": withOptions, "a": map[string]any{}},
			},
		},
		{
			name:     "resets the options of an existing feature",
			input:    `{"features":{"a":{"version":"1"}}}`,
			features: []string{"a"},
			want:     map[string]any{featuresKey: featureSet("a")},
		},
		{
			name:     "keeps existing features for an empty list",
			input:    `{"features":{"x":{}}}`,
			features: nil,
			want:     map[string]any{featuresKey: featureSet("x")},
		},
	}
}

func TestAddFeaturesMergesIntoConfig(t *testing.T) {
	tests := append(mergeIntoMissingFeaturesCases(), mergeIntoExistingFeaturesCases()...)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, path := writeDevcontainer(t, []byte(tt.input))

			require.NoError(t, addFeaturesToDevcontainer(root, tt.features))

			require.Equal(t, tt.want, readTestConfig(t, path))
		})
	}
}

func TestAddFeaturesWritesTabIndentedJSONWithoutTrailingNewline(t *testing.T) {
	root, path := writeDevcontainer(t, []byte(ubuntuConfig))

	require.NoError(t, addFeaturesToDevcontainer(root, []string{"a"}))

	want := "{\n\t\"features\": {\n\t\t\"a\": {}\n\t},\n\t\"image\": \"ubuntu\"\n}"
	require.Equal(t, want, string(readTestFile(t, path)))
}

func TestAddFeaturesWithoutDevcontainerIsANoOp(t *testing.T) {
	root := t.TempDir()

	require.NoError(t, addFeaturesToDevcontainer(root, []string{goFeature}))

	entries, err := os.ReadDir(root)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestAddFeaturesEditsRootDevcontainerFile(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, ".devcontainer.json")
	require.NoError(t, os.WriteFile(path, []byte(ubuntuConfig), 0o600))

	require.NoError(t, addFeaturesToDevcontainer(root, []string{"a"}))

	want := map[string]any{imageKey: ubuntuImage, featuresKey: featureSet("a")}
	require.Equal(t, want, readTestConfig(t, path))
}

func TestAddFeaturesPrefersDevcontainerFolderOverRootFile(t *testing.T) {
	root, folderPath := writeDevcontainer(t, []byte(`{"image":"folder"}`))
	rootPath := filepath.Join(root, ".devcontainer.json")
	rootContent := []byte(`{"image":"root"}`)
	require.NoError(t, os.WriteFile(rootPath, rootContent, 0o600))

	require.NoError(t, addFeaturesToDevcontainer(root, []string{"a"}))

	require.Contains(t, readTestConfig(t, folderPath), featuresKey)
	require.Equal(t, rootContent, readTestFile(t, rootPath))
}

func TestAddFeaturesRejectsInvalidDevcontainerAndLeavesItUntouched(t *testing.T) {
	tests := []struct {
		name  string
		input string
	}{
		{name: "truncated json", input: `{"image": `},
		{name: "syntax error", input: `{"image": }`},
		{name: "top level array", input: `[1]`},
		{name: "literal null", input: `null`},
		{name: "null with a comment", input: "// none\nnull\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			root, path := writeDevcontainer(t, []byte(tt.input))

			err := addFeaturesToDevcontainer(root, []string{goFeature})

			require.ErrorContains(t, err, "parse devcontainer.json")
			require.Equal(t, tt.input, string(readTestFile(t, path)))
		})
	}
}

func TestAddFeaturesReportsTheJSONCParseError(t *testing.T) {
	for _, input := range []string{`{"image": `, `{"image": }`} {
		_, wantErr := hujson.Standardize([]byte(input))
		require.Error(t, wantErr)
		root, _ := writeDevcontainer(t, []byte(input))

		err := addFeaturesToDevcontainer(root, []string{goFeature})

		require.ErrorContains(t, err, wantErr.Error())
		require.NotNil(t, errors.Unwrap(err), "the parse error stays wrapped")
	}
}

func TestAddFeaturesWrapsTheDecodeError(t *testing.T) {
	root, _ := writeDevcontainer(t, []byte(`[1]`))

	err := addFeaturesToDevcontainer(root, []string{goFeature})

	var typeErr *json.UnmarshalTypeError
	require.ErrorAs(t, err, &typeErr)
}

func TestAddFeaturesNamesTheNullConfig(t *testing.T) {
	root, _ := writeDevcontainer(t, []byte(`null`))

	err := addFeaturesToDevcontainer(root, []string{goFeature})

	require.ErrorContains(t, err, "must be a JSON object, not null")
}

func TestAddFeaturesReportsReadError(t *testing.T) {
	root := t.TempDir()
	dirAsFile := filepath.Join(root, ".devcontainer", "devcontainer.json")
	require.NoError(t, os.MkdirAll(dirAsFile, 0o700))

	err := addFeaturesToDevcontainer(root, []string{goFeature})

	require.ErrorContains(t, err, "read devcontainer.json")
	var pathErr *fs.PathError
	require.ErrorAs(t, err, &pathErr)
}

func TestAddFeaturesReturnsWriteErrorAndLeavesFileUntouched(t *testing.T) {
	if runtime.GOOS == "windows" || os.Geteuid() == 0 {
		t.Skip("read-only files are writable here")
	}
	root, path := writeDevcontainer(t, []byte(ubuntuConfig))
	require.NoError(t, os.Chmod(path, 0o400))

	err := addFeaturesToDevcontainer(root, []string{goFeature})

	require.ErrorIs(t, err, fs.ErrPermission)
	require.Equal(t, ubuntuConfig, string(readTestFile(t, path)))
}
