package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExcludeFromGitAddsEachEntryOnce(t *testing.T) {
	folder := t.TempDir()
	info := filepath.Join(folder, ".git", "info")
	require.NoError(t, os.MkdirAll(info, 0o750))
	exclude := filepath.Join(info, "exclude")
	require.NoError(t, os.WriteFile(exclude, []byte("*.log"), 0o600))

	require.NoError(t, ExcludeFromGit(folder, ".devcontainer.devsy.json"))
	require.NoError(t, ExcludeFromGit(folder, ".devcontainer.devsy.json"))

	got, err := os.ReadFile(exclude) // #nosec G304 -- test temp file
	require.NoError(t, err)
	assert.Equal(t, "*.log\n/.devcontainer.devsy.json\n", string(got))
}
