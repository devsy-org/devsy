package mcp

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompareStartBuildsTheCommandAndNeedsPermissionForTrust(t *testing.T) {
	t.Setenv("DEVSY_HOME", t.TempDir())
	in := compareStartInput{
		Name: "fix", Source: "/repo", Task: "Fix it", Agents: []string{"claude", "mine=./a.sh"},
		Tries: 2, TestCommand: "make test", TimeoutSeconds: 90, TrustRepository: true,
	}
	var started []string
	start := func(args []string, _ string) error {
		started = args
		return nil
	}

	_, err := (&ServeCmd{GlobalFlags: &flags.GlobalFlags{}}).compareStart(in, start)
	require.ErrorIs(t, err, errTrustNotAllowed)
	assert.Nil(t, started)

	cmd := &ServeCmd{GlobalFlags: &flags.GlobalFlags{}, AllowTrustRepository: true}
	out, err := cmd.compareStart(in, start)
	require.NoError(t, err)
	assert.Equal(t, "fix", out.Name)
	assert.Equal(t, []string{
		"compare", "run", "fix", "--task=Fix it", "--source=/repo",
		"--agent=claude", "--agent=mine=./a.sh", "--tries=2", "--test-cmd=make test",
		"--timeout=1m30s", "--trust-repository",
	}, started)

	_, err = cmd.compareStart(compareStartInput{Name: "Bad Name"}, start)
	require.Error(t, err)
	_, err = cmd.compareStatus(t.Context(), "missing")
	require.Error(t, err)
}
