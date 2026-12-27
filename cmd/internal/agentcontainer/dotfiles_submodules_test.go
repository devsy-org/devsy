//go:build !windows

package agentcontainer

import (
	"testing"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/stretchr/testify/require"
)

func TestDeferredHooksDotfilesSubmodules(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		cmd, err := buildDeferredHooksCmd(deferredHooksArgs{dotfilesSubmodules: enabled})
		require.NoError(t, err)
		if enabled {
			require.Contains(t, cmd.Args, names.Flag(names.DotfilesSubmodules))
		} else {
			require.NotContains(t, cmd.Args, names.Flag(names.DotfilesSubmodules))
		}
	}
}
