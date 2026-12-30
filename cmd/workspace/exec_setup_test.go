package workspace

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/stretchr/testify/require"
)

func TestExecRejectsAmbiguousSetupGate(t *testing.T) {
	const workspaceName = "example"
	const requiredRun = "--require-setup=one"
	for _, args := range [][]string{
		{"--require-setup=", workspaceName},
		{"--require-setup=latest", workspaceName},
		{"--setup-timeout=1s", workspaceName},
		{requiredRun, "--setup-timeout=-1s", workspaceName},
		{requiredRun, "--container-id=direct"},
		{requiredRun},
	} {
		cmd := NewExecCmd(&flags.GlobalFlags{})
		cmd.SetArgs(append(args, "--", "true"))
		require.ErrorContains(t, cmd.Execute(), "--require-setup", args)
	}
}
