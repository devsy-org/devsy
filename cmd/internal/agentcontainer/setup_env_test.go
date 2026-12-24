//go:build !windows

package agentcontainer

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFillContainerEnvRecordsADefaultedPath(t *testing.T) {
	configured := "/opt/tool"
	for name, tc := range map[string]struct {
		remoteEnv map[string]*string
		want      bool
	}{
		"no configured PATH": {nil, true},
		"configured PATH":    {map[string]*string{"PATH": &configured}, false},
	} {
		t.Run(name, func(t *testing.T) {
			result := &config.Result{MergedConfig: &config.MergedDevContainerConfig{}}
			result.MergedConfig.RemoteEnv = tc.remoteEnv

			require.NoError(t, fillContainerEnv(result))

			assert.Equal(t, tc.want, result.DefaultRemotePath)
		})
	}
}
