package snapshot

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAnUnfinishedRestoreStartsFromACleanTarget(t *testing.T) {
	target := t.TempDir()
	partial := filepath.Join(target, "half.txt")
	require.NoError(t, os.WriteFile(partial, nil, 0o600))

	require.NoError(t, prepareTarget(target, false))
	assert.FileExists(t, partial)
	assert.True(t, Unfinished(target))

	require.NoError(t, prepareTarget(target, false))
	assert.NoFileExists(t, partial)
	assert.True(t, Unfinished(target))
}
