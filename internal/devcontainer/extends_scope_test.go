package devcontainer

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/restricted"
	"github.com/devsy-org/devsy/internal/trust"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestExtendsOutsideTheRepositoryNeedsTrust(t *testing.T) {
	root := t.TempDir()
	repo := filepath.Join(root, "repo")
	require.NoError(t, os.MkdirAll(filepath.Join(repo, ".devcontainer"), 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(root, "other.json"), []byte(`{}`), 0o600))
	r := &runner{
		localWorkspaceFolder: repo,
		workspaceConfig:      &provider.AgentWorkspaceInfo{Workspace: &provider.Workspace{}},
	}

	for _, ref := range []string{"../../other.json", "registry.example/team/base:latest"} {
		require.NoError(t, os.WriteFile(
			filepath.Join(repo, ".devcontainer", "devcontainer.json"),
			[]byte(`{"image":"alpine","extends":"`+ref+`"}`), 0o600,
		))
		var untrusted *trust.UntrustedError
		err := r.checkExtendsScope(UpOptions{HostTrust: trust.Ask})
		require.ErrorAs(t, err, &untrusted, ref)
		err = r.checkExtendsScope(
			UpOptions{RestrictHostAccess: true},
		)
		require.ErrorIs(t, err, restricted.ErrHostAccess, ref)
		require.NoError(t, r.checkExtendsScope(UpOptions{}), ref)
		for _, source := range []string{"none", "image:alpine"} {
			options := UpOptions{}
			options.DevContainerSource, options.HostTrust = source, trust.Ask
			require.NoError(t, r.checkExtendsScope(options), source)
		}
	}
}
