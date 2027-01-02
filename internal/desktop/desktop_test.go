package desktop

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithFeatureAddsTheDesktopAndKeepsOptions(t *testing.T) {
	added, err := WithFeature(`{"ghcr.io/x/y:1":{}}`)
	require.NoError(t, err)
	assert.JSONEq(t, `{"ghcr.io/x/y:1":{},"devsy:desktop":{}}`, added)

	kept, err := WithFeature(`{"devsy:desktop":{"browser":false}}`)
	require.NoError(t, err)
	assert.JSONEq(t, `{"devsy:desktop":{"browser":false}}`, kept)

	_, err = WithFeature("not json")
	assert.Error(t, err)
}

func TestExtractWritesAStableExecutableFeature(t *testing.T) {
	parent := t.TempDir()
	first, err := Extract(parent)
	require.NoError(t, err)
	second, err := Extract(parent)
	require.NoError(t, err)
	assert.Equal(t, first, second)

	for _, name := range []string{"devcontainer-feature.json", "install.sh", "devsy-desktop"} {
		_, err := os.Stat(filepath.Join(first, name))
		require.NoError(t, err)
	}
	// #nosec G304 -- the path is under the test's temporary directory.
	session, err := os.ReadFile(filepath.Join(first, "session.sh"))
	require.NoError(t, err)
	assert.Contains(t, string(session), "127.0.0.1:"+strconv.Itoa(Port))
}
