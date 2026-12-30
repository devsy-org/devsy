package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	provider2 "github.com/devsy-org/devsy/pkg/provider"
	v1 "github.com/google/go-containerregistry/pkg/v1"
	"github.com/google/go-containerregistry/pkg/v1/empty"
	"github.com/google/go-containerregistry/pkg/v1/layout"
	"github.com/google/go-containerregistry/pkg/v1/mutate"
	"github.com/stretchr/testify/require"
)

func TestSaveImageConfig_KeepsConfigAndDeletesLayout(t *testing.T) {
	image, err := mutate.Config(empty.Image, v1.Config{
		Env:        []string{"FROM_IMAGE=a b"},
		WorkingDir: "/srv/app",
	})
	require.NoError(t, err)
	layoutPath := filepath.Join(t.TempDir(), "layout")
	written, err := layout.Write(layoutPath, empty.Index)
	require.NoError(t, err)
	require.NoError(t, written.AppendImage(image))
	output := filepath.Join(t.TempDir(), "image.json")

	require.NoError(t, saveImageConfig(layoutPath, output))

	file, err := os.Open(output) // #nosec G304 -- test-owned path
	require.NoError(t, err)
	defer func() { _ = file.Close() }()
	saved, err := v1.ParseConfigFile(file)
	require.NoError(t, err)
	require.Equal(t, []string{"FROM_IMAGE=a b"}, saved.Config.Env)
	require.Equal(t, "/srv/app", saved.Config.WorkingDir)
	require.NoDirExists(t, layoutPath)
}

func TestSaveImageConfig_FailsWithoutImage(t *testing.T) {
	layoutPath := filepath.Join(t.TempDir(), "layout")
	_, err := layout.Write(layoutPath, empty.Index)
	require.NoError(t, err)
	output := filepath.Join(t.TempDir(), "image.json")

	require.Error(t, saveImageConfig(layoutPath, output))
	require.NoFileExists(t, output)
}

func TestBuildDockerlessArgs(t *testing.T) {
	t.Setenv(DockerlessContextEnvVar, "/workspaces/app")
	t.Setenv(DockerlessDockerfileEnv, "/workspaces/app/Dockerfile")
	t.Setenv(DockerlessTargetEnvVar, "final")
	t.Setenv(DockerlessBuildArgsEnvVar, `["FLAVOR=a b"]`)
	options := &provider2.ProviderDockerlessOptions{RegistryCache: "registry.example/cache"}
	opts := DockerlessBuildOptions{
		DockerlessOptions: options,
		SetupInfo: &config.Result{
			SubstitutionContext: &config.SubstitutionContext{},
			MergedConfig:        &config.MergedDevContainerConfig{},
		},
	}

	args, err := buildDockerlessArgs("/usr/local/bin/devsy", opts)
	require.NoError(t, err)
	require.Contains(t, args, "--materialize")
	lines := strings.Join(args, "\n") + "\n"
	for _, pair := range [][]string{
		{"--context", "/workspaces/app"},
		{"--dockerfile", "/workspaces/app/Dockerfile"},
		{"--target", "final"},
		{"--build-arg", "FLAVOR=a b"},
		{"--ignore-path", "/usr/local/bin/devsy"},
		{"--ignore-path", "/busybox"},
		{"--cache-repo", "registry.example/cache"},
	} {
		require.Contains(t, lines, strings.Join(pair, "\n")+"\n")
	}

	options.RegistryCache = ""
	args, err = buildDockerlessArgs("/usr/local/bin/devsy", opts)
	require.NoError(t, err)
	require.NotContains(t, args, "--cache")

	t.Setenv(DockerlessBuildArgsEnvVar, "not json")
	_, err = buildDockerlessArgs("/usr/local/bin/devsy", opts)
	require.Error(t, err)
}

func TestCheckBuilder(t *testing.T) {
	executor := filepath.Join(t.TempDir(), "executor")
	require.ErrorContains(t, checkBuilder(executor), "--recreate")

	require.NoError(t, os.WriteFile(executor, nil, 0o600))
	require.NoError(t, checkBuilder(executor))
}

func TestRestoreWorkingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "workspace")

	restoreWorkingDir(dir)
	require.DirExists(t, dir)

	kept := filepath.Join(dir, "from-image")
	require.NoError(t, os.WriteFile(kept, []byte("kept"), 0o600))
	restoreWorkingDir(dir)
	require.FileExists(t, kept)
}
