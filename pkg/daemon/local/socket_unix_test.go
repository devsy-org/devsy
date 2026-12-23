//go:build !windows

package local

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestListenAllowsOnlyTheOwner(t *testing.T) {
	t.Chdir(t.TempDir())
	addr := "daemon.sock"

	listener, err := listen(addr)
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })

	info, err := os.Stat(addr)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), info.Mode().Perm())
}
