package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/internal/token"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestStdioHostKeyIsStableForAWorkspace(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	ws := &provider.Workspace{ID: "stable", Context: config.DefaultContext}

	first := stdioHostKeyToken(ws)
	second := stdioHostKeyToken(ws)
	other := stdioHostKeyToken(&provider.Workspace{ID: "other", Context: config.DefaultContext})

	parsed, err := token.ParseToken(first)
	require.NoError(t, err)
	require.NotEmpty(t, parsed.HostKey)
	require.Equal(t, first, second)
	require.NotEqual(t, first, other)
}
