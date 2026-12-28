//go:build !windows

package agentcontainer

import (
	"testing"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/stretchr/testify/require"
)

func TestDeferredHooksDotfilesTargetPath(t *testing.T) {
	cmd, err := buildDeferredHooksCmd(deferredHooksArgs{dotfilesTargetPath: "~/my dotfiles"})
	require.NoError(t, err)
	require.Contains(t, cmd.Args, names.Flag(names.DotfilesTargetPath))
	require.Contains(t, cmd.Args, "~/my dotfiles")
}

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
