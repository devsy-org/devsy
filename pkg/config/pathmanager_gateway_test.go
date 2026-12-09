package config

import (
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
)

// outOfTreePathManager is an implementation outside this package: it embeds a
// PathManager and overrides one method, and knows nothing about the gateway.
type outOfTreePathManager struct {
	PathManager
	data string
}

func (m outOfTreePathManager) DataDir() (string, error) { return m.data, nil }

func TestGatewayDirWorksForAnyPathManager(t *testing.T) {
	data := t.TempDir()
	got, err := GatewayDir(
		outOfTreePathManager{PathManager: NewReadOnlyPathManagerForHome(t.TempDir()), data: data},
	)
	require.NoError(t, err)
	require.Equal(t, filepath.Join(data, "gateway"), got)
}
