package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	providerpkg "github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCheckReusableRejectsAnotherBranchFolder(t *testing.T) {
	t.Setenv(config.EnvHome, t.TempDir())
	folder := t.TempDir()
	require.NoError(t, providerpkg.SaveWorkspaceConfig(&providerpkg.Workspace{
		ID: "repo-fix-login", Context: config.DefaultContext,
		Source: providerpkg.WorkspaceSource{LocalFolder: folder},
	}))

	same := ResolveParams{Worktree: &providerpkg.WorkspaceWorktree{Path: folder}}
	assert.NoError(t, checkReusable(config.DefaultContext, "repo-fix-login", same))
	other := ResolveParams{Worktree: &providerpkg.WorkspaceWorktree{Path: t.TempDir()}}
	assert.ErrorContains(t, checkReusable(config.DefaultContext, "repo-fix-login", other),
		"already exists for something else")
}
