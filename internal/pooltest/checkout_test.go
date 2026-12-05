package pooltest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCheckoutIgnoresInheritedGitState(t *testing.T) {
	const outerConfig = `{"image":"outer"}`
	const innerConfig = `{"image":"inner"}`
	outer, outerPin := Checkout(t, outerConfig)
	configRoot, err := os.OpenRoot(t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, configRoot.Close()) })
	const global = "global.gitconfig"
	require.NoError(t, configRoot.WriteFile(global, []byte("[core]\n\tbare = true\n"), 0o600))
	t.Setenv("GIT_DIR", filepath.Join(outer, ".git"))
	t.Setenv("GIT_WORK_TREE", outer)
	t.Setenv("GIT_INDEX_FILE", filepath.Join(outer, ".git", "index"))
	t.Setenv("GIT_CONFIG_GLOBAL", filepath.Join(configRoot.Name(), global))
	t.Setenv("GIT_CONFIG_COUNT", "1")
	t.Setenv("GIT_CONFIG_KEY_0", "core.bare")
	t.Setenv("GIT_CONFIG_VALUE_0", "true")

	inner, pin := Checkout(t, innerConfig)
	require.NotEqual(t, outerPin, pin)
	require.Equal(t, innerConfig, readFixtureFile(t, inner, ConfigPath))
	require.Equal(t, outerConfig, readFixtureFile(t, outer, ConfigPath))
	require.Equal(t, outerPin+"\n", readFixtureFile(t, outer, ".git/refs/heads/main"))
}

func readFixtureFile(t *testing.T, dir, path string) string {
	t.Helper()
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	defer func() { require.NoError(t, root.Close()) }()
	b, err := root.ReadFile(path)
	require.NoError(t, err)
	return string(b)
}
