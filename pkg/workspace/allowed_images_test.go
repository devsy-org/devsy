package workspace

import (
	"testing"

	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKeepAllowedImagesRefusesProvidersThatBuildElsewhere(t *testing.T) {
	proxy := &providerpkg.ProviderConfig{Name: "pro"}
	proxy.Exec.Proxy = &providerpkg.ProxyCommands{}
	workspace := &providerpkg.Workspace{}

	require.Error(t, keepAllowedImages(proxy, workspace, []string{"alpine"}))
	require.NoError(t, keepAllowedImages(proxy, workspace, nil))
	assert.Empty(t, workspace.AllowedImages)
}
