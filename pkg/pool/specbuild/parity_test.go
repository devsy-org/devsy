package specbuild

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/devsy-org/devsy/pkg/pool/spawnpolicy"
	"github.com/stretchr/testify/require"
)

func TestLocalInheritanceMatchesSharedParser(t *testing.T) {
	req := request(t)
	root, err := filepath.Abs("testdata/inheritance")
	require.NoError(t, err)
	req.SourceDir, req.WorkspaceRoot = root, root
	source, policy, err := pathPolicy(req)
	require.NoError(t, err)
	req.SourceDir = source

	raw, err := load(source, req.DevcontainerPath)
	require.NoError(t, err)
	shared, err := config.ParseDevContainerJSONFile(
		t.Context(),
		filepath.Join(source, req.DevcontainerPath),
	)
	require.NoError(t, err)
	require.JSONEq(t, configJSON(t, shared), configJSON(t, raw))

	var resolved config.DevContainerConfig
	sub := config.SubstitutionContext{
		LocalWorkspaceFolder:     source,
		ContainerWorkspaceFolder: shared.WorkspaceFolder,
	}
	require.NoError(t, config.Substitute(&sub, shared, &resolved))
	pool, err := checkedConfig(req, raw, policy)
	require.NoError(t, err)
	golden, err := os.ReadFile("testdata/inheritance/resolved.json")
	require.NoError(t, err)
	require.JSONEq(t, string(golden), configJSON(t, resolved))
	require.JSONEq(t, string(golden), configJSON(t, pool))

	images := &fakeImages{}
	built, err := Prepare(t.Context(), req, images)
	checkRefusal(
		t,
		built,
		err,
		spawnpolicy.Refusal{Reason: spawnpolicy.ReasonConfig, Field: fieldContainerEnv},
	)
	require.Empty(t, images.calls)
}

func TestPoolInheritanceDeliberateDifferences(t *testing.T) {
	t.Setenv("POOL_PARITY_TEST_PARENT", "parent.json")
	for _, tc := range []struct {
		name string
		body string
		want spawnpolicy.Refusal
	}{
		{
			"non-local extends is refused",
			`{"extends":"oci://registry.invalid/example/config:latest"}`,
			spawnpolicy.Refusal{Reason: spawnpolicy.ReasonConfig, Field: fieldExtends},
		},
		{
			"host environment is never read",
			`{"extends":"${localEnv:POOL_PARITY_TEST_PARENT}"}`,
			spawnpolicy.Refusal{Reason: spawnpolicy.ReasonHostEnvRef, Field: "config"},
		},
		{
			"features are never fetched",
			`{"features":{"./missing-feature":{}}}`,
			spawnpolicy.Refusal{Reason: spawnpolicy.ReasonConfig, Field: "features"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, images := request(t), &fakeImages{}
			put(t, req, "parent.json", `{"image":"example:test"}`)
			put(t, req, req.DevcontainerPath, tc.body)
			built, err := Prepare(t.Context(), req, images)
			checkRefusal(t, built, err, tc.want)
			require.Empty(t, images.calls)
		})
	}
}

func configJSON(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	require.NoError(t, err)
	return string(data)
}
