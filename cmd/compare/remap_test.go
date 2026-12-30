package compare

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/compare"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	remapTestFrom = "old"
	remapTestTo   = "renamed"
	remapTestName = "demo"
)

func TestRemapProviderRefusesInvalidInput(t *testing.T) {
	const invalidTo = "invalid --to"
	cases := []struct{ name, comparison, from, to, message string }{
		{"missing from", remapTestName, "", remapTestTo, "invalid --from"},
		{"missing to", remapTestName, remapTestFrom, "", invalidTo},
		{"invalid from", remapTestName, "../old", remapTestTo, "invalid --from"},
		{"invalid to", remapTestName, remapTestFrom, "New", invalidTo},
		{"too long", remapTestName, remapTestFrom, strings.Repeat("a", 33), invalidTo},
		{"same", remapTestName, remapTestTo, remapTestTo, "different providers"},
		{"invalid comparison", "../demo", remapTestFrom, remapTestTo, "invalid name"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(config.EnvHome, t.TempDir())
			t.Setenv(config.EnvConfig, filepath.Join(t.TempDir(), "config.yaml"))
			assert.ErrorContains(t, execute(t, "remap-provider", tc.comparison,
				"--from", tc.from, "--to", tc.to), tc.message)
		})
	}
}

func TestRemapProviderRefusesUnsafeState(t *testing.T) {
	cases := []struct {
		name, placement, message string
		manifests                []string
		state                    string
	}{
		{
			"old installed",
			remapTestFrom,
			"still installed",
			[]string{remapTestFrom, remapTestTo},
			config.BoolTrue,
		},
		{"new missing", remapTestFrom, "not installed", nil, config.BoolTrue},
		{"new unconfigured", remapTestFrom, "not initialized", []string{remapTestTo}, ""},
		{"new not initialized", remapTestFrom, "not initialized", []string{remapTestTo}, "false"},
		{"no placements", "unrelated", "no placements", []string{remapTestTo}, config.BoolTrue},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			configFile := filepath.Join(t.TempDir(), "config.yaml")
			t.Setenv(config.EnvConfig, configFile)
			store := saved(t, &compare.Candidate{ID: "candidate", Provider: tc.placement})
			if tc.state != "" {
				data := fmt.Sprintf(
					"contexts:\n  default:\n    providers:\n      renamed:\n        initialized: %s\n",
					tc.state,
				)
				require.NoError(t, os.WriteFile(configFile, []byte(data), 0o600))
			}
			for _, name := range tc.manifests {
				installRemapProvider(t, name)
			}
			before, err := store.Load(remapTestName)
			require.NoError(t, err)

			require.ErrorContains(t, execute(t, "remap-provider", remapTestName,
				"--from", remapTestFrom, "--to", remapTestTo), tc.message)

			after, err := store.Load(remapTestName)
			require.NoError(t, err)
			assert.Equal(t, before, after)
		})
	}
}

func installRemapProvider(t *testing.T, name string) {
	t.Helper()
	pm := config.NewReadOnlyPathManager()
	dir, err := pm.ProviderDir(config.DefaultContext, name)
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll(dir, 0o700))
	data := fmt.Sprintf(`{"name":%q,"exec":{"command":["true"]}}`, name)
	require.NoError(
		t,
		os.WriteFile(filepath.Join(dir, provider.ProviderConfigFile), []byte(data), 0o600),
	)
}
