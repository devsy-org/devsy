package up

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/client/clientimplementation"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/require"
)

func TestMergeDevsyUpOptionsPreservesCLILists(t *testing.T) {
	for _, payload := range []string{
		"", `{"skipPostStart":true}`, `{"workspaceEnv":null,"initEnv":[],"prebuildRepositories":null,"ideOptions":[]}`,
	} {
		t.Run(payload, func(t *testing.T) {
			t.Setenv(config.EnvFlagsUp, payload)
			opts := provider.CLIOptions{
				WorkspaceEnv: []string{"FROM_CLI=workspace"},
				InitEnv:      []string{"AT_INIT=local"},
				PrebuildRepositories: []string{
					"registry.example/project",
				},
				IDEOptions: []string{"PORT=3102"},
			}
			require.NoError(t, mergeDevsyUpOptions(&opts))
			require.Equal(t, []string{"FROM_CLI=workspace"}, opts.WorkspaceEnv)
			require.Equal(t, []string{"AT_INIT=local"}, opts.InitEnv)
			require.Equal(t, []string{"registry.example/project"}, opts.PrebuildRepositories)
			require.Equal(t, []string{"PORT=3102"}, opts.IDEOptions)
		})
	}
}

func TestMergeDevsyUpOptionsCombinesProxyLists(t *testing.T) {
	opts := provider.CLIOptions{
		WorkspaceEnv: []string{"API=one", "WEB=two"},
		InitEnv:      []string{"MODE=first", "BUILD=two"},
		PrebuildRepositories: []string{
			"cli/image",
			"backup/image",
		},
		IDEOptions: []string{"X=1", "Y=2"},
	}
	proxy := provider.CLIOptions{
		WorkspaceEnv: []string{"C=three"}, InitEnv: []string{"MODE=last"},
		PrebuildRepositories: []string{"proxy/image"}, IDEOptions: []string{"X=3"},
	}
	proxy.SkipPostStart = true
	encoded := clientimplementation.EncodeOptions(proxy, config.EnvFlagsUp)
	t.Setenv(config.EnvFlagsUp, encoded[config.EnvFlagsUp])
	require.NoError(t, mergeDevsyUpOptions(&opts))
	require.True(t, opts.SkipPostStart)
	require.Equal(t, []string{"API=one", "WEB=two", "C=three"}, opts.WorkspaceEnv)
	require.Equal(t, []string{"MODE=first", "BUILD=two", "MODE=last"}, opts.InitEnv)
	require.Equal(
		t,
		[]string{"cli/image", "backup/image", "proxy/image"},
		opts.PrebuildRepositories,
	)
	require.Equal(t, []string{"X=1", "Y=2", "X=3"}, opts.IDEOptions)
}

func TestMergeDevsyUpOptionsRejectsRepeatedWorkspaceNames(t *testing.T) {
	t.Setenv(config.EnvFlagsUp, `{"workspaceEnv":["MODE=second"]}`)
	cmd := &UpCmd{GlobalFlags: &flags.GlobalFlags{}}
	cmd.WorkspaceEnv = []string{"MODE=local"}
	require.ErrorContains(
		t,
		cmd.prepareDetached(testEnvConfig()),
		`"MODE" is assigned more than once`,
	)
}
