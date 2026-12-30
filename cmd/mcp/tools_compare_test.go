package mcp

import (
	"os"
	"testing"

	comparecmd "github.com/devsy-org/devsy/cmd/compare"
	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/compare"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fixedProvider = "docker"

func TestCompareStartBuildsTheCommandAndNeedsPermissionForTrust(t *testing.T) {
	t.Setenv("DEVSY_HOME", t.TempDir())
	in := compareStartInput{
		Name: "fix", Source: "/repo", Task: "Fix it", Agents: []string{"claude", "mine=./a.sh"},
		Tries: 2, TestCommand: "make test", TimeoutSeconds: 90, TrustRepository: true,
		CandidateProviders: map[string]string{"mine-2": "incus", "claude-1": fixedProvider},
	}
	var started []string
	start := func(args []string, _ string) (<-chan error, error) {
		started = args
		store, err := comparecmd.OpenStore(&flags.GlobalFlags{})
		require.NoError(t, err)
		return nil, store.Save(&compare.Comparison{Name: args[2]})
	}

	_, err := (&ServeCmd{GlobalFlags: &flags.GlobalFlags{}}).compareStart(in, start)
	require.ErrorIs(t, err, errTrustNotAllowed)
	assert.Nil(t, started)

	cmd := &ServeCmd{GlobalFlags: &flags.GlobalFlags{}, AllowTrustRepository: true}
	out, err := cmd.compareStart(in, start)
	require.NoError(t, err)
	assert.Equal(t, "fix", out.Name)
	assert.Equal(t, []string{
		"agent", "compare", "run", "fix", "--task=Fix it", "--source=/repo",
		"--agent=claude", "--agent=mine=./a.sh",
		"--candidate-provider=claude-1=docker", "--candidate-provider=mine-2=incus",
		"--tries=2", "--test-cmd=make test",
		"--timeout=1m30s", "--trust-repository",
	}, started)

	_, err = cmd.compareStart(compareStartInput{Name: "Bad Name"}, start)
	require.Error(t, err)
	_, err = cmd.compareStatus(t.Context(), "missing")
	require.Error(t, err)
}

func TestCompareStartRefusesConflictingPlacement(t *testing.T) {
	cmd := &ServeCmd{GlobalFlags: &flags.GlobalFlags{Provider: fixedProvider}}
	for _, mapping := range []map[string]string{
		{"mine": "incus"}, {"mine": ""}, {"": fixedProvider}, {"mine=other": fixedProvider},
	} {
		in := compareStartInput{Name: "placement", CandidateProviders: mapping}
		_, err := cmd.compareStart(in, func([]string, string) (<-chan error, error) {
			t.Fatal("started a comparison with a conflicting provider")
			return nil, os.ErrInvalid
		})
		require.ErrorContains(t, err, "provider")
	}
}

func TestCompareStartReportsARunThatExitsAtOnce(t *testing.T) {
	t.Setenv("DEVSY_HOME", t.TempDir())
	start := func(_ []string, logPath string) (<-chan error, error) {
		require.NoError(t, os.WriteFile(logPath, []byte("unknown agent \"nope\""), 0o600))
		exited := make(chan error, 1)
		exited <- nil
		return exited, nil
	}

	_, err := (&ServeCmd{GlobalFlags: &flags.GlobalFlags{}}).compareStart(
		compareStartInput{Name: "bad", Source: "/repo", Task: "t", Agents: []string{"nope"}}, start)

	assert.ErrorContains(t, err, "unknown agent")
}

func TestCompareStartPassesOnlySignInSecrets(t *testing.T) {
	require.NoError(t, checkAgentSecrets([]string{"ANTHROPIC_API_KEY", "CODEX_API_KEY"}))
	require.ErrorContains(t, checkAgentSecrets([]string{"DEPLOY_KEY"}), "not an agent sign-in")
	assert.Error(t, checkAgentSecrets([]string{"DEPLOY_KEY,target=GH_TOKEN"}))
}
