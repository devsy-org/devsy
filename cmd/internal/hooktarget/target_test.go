package hooktarget

import (
	"encoding/json"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

func TestResolveRemoteValuesOnce(t *testing.T) {
	target := Target{
		env: []string{
			"VALUE=a=b",
			"EMPTY=",
			"TEMPLATE=${containerEnv:VALUE}",
			"UNUSED=private-input",
		},
	}
	merged := &config.MergedDevContainerConfig{}
	merged.RemoteEnv = map[string]*string{
		"EXPANDED": new(
			"${containerEnv:VALUE}/${containerEnv:EMPTY:default}/${containerEnv:ABSENT}",
		),
		"DEFAULT": new("${containerEnv:MISSING:a:b}"),
		"ONCE":    new("${containerEnv:TEMPLATE}"),
		"OTHER":   new("${localEnv:VALUE}"),
		"REMOVED": nil,
	}
	merged.ContainerEnv = map[string]string{"VALUE": "different"}
	result, err := target.Resolve(merged)
	require.NoError(t, err)
	require.Equal(t, map[string]*string{
		"EXPANDED": new("a=b//"),
		"DEFAULT":  new("a:b"),
		"ONCE":     new("${containerEnv:VALUE}"),
		"OTHER":    new("${localEnv:VALUE}"),
		"REMOVED":  nil,
	}, result.MergedConfig.RemoteEnv)
	require.Equal(t, "different", result.MergedConfig.ContainerEnv["VALUE"])
	data, err := json.Marshal(result)
	require.NoError(t, err)
	require.NotContains(t, string(data), "private-input")
}
