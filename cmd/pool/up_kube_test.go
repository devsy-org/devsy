package pool

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/pool/poolconfig"
	"github.com/devsy-org/devsy/internal/secrets"
	"github.com/stretchr/testify/require"
)

func clusterSpec(options map[string]string) poolconfig.Spec {
	return poolconfig.Spec{Provider: poolconfig.Provider{Name: kubernetesName, Options: options}}
}

func TestClusterPreparerNeedsPushedImages(t *testing.T) {
	_, err := clusterPreparer(clusterSpec(map[string]string{optionImage: "r/p@sha256:a"}))
	require.ErrorContains(t, err, "spec.provider.options."+optionSidecar)
}

func TestClusterPreparerUsesThePushedImagesAtTheirCommit(t *testing.T) {
	spec := clusterSpec(map[string]string{
		optionImage: "r/job", optionSidecar: "r/proxy", optionFolder: "/workspaces/api",
		optionCommit: "abc",
	})
	spec.Egress.Default = "deny"
	prepare, err := clusterPreparer(spec)
	require.NoError(t, err)
	built, err := prepare(t.Context(), "abc")
	require.NoError(t, err)
	got, ok := built.Spec()
	require.True(t, ok)
	require.Equal(t, "r/job", got.Image)
	require.Equal(t, "r/proxy", got.Egress.Image)
	require.Equal(t, "/workspaces/api", built.WorkspaceFolder())
	_, err = prepare(t.Context(), "other")
	require.Error(t, err)
}

func TestFileSecretsReadOnlyInsideTheirDirectory(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "KEY"), []byte("value\n"), 0o600))
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	t.Cleanup(func() { _ = root.Close() })
	resolve := fileSecrets(root)
	value, err := resolve(t.Context(), secrets.SecretRef{Name: "KEY"})
	require.NoError(t, err)
	require.Equal(t, "value", value)
	_, err = resolve(t.Context(), secrets.SecretRef{Name: "../KEY"})
	require.Error(t, err)
}
