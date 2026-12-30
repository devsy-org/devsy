package compare

import (
	"bytes"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlanRejectsInvalidNewRun(t *testing.T) {
	for _, tc := range []struct {
		name    string
		args    []string
		message string
	}{
		{"mapping", []string{"--candidate-provider", "try=remote"}, `no candidate "try"`},
		{"source", nil, "not a git repository with a working folder"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv(config.EnvHome, home)
			t.Setenv(config.EnvConfig, filepath.Join(home, "config.yaml"))
			store, err := OpenStore(&flags.GlobalFlags{})
			require.NoError(t, err)
			args := []string{
				"run", "plan", "--dry-run", "--task=test", "--agent=try=true",
				"--tries=2", "--source", home,
			}
			require.ErrorContains(t, execute(t, append(args, tc.args...)...), tc.message)
			assert.NoDirExists(t, store.Root)
		})
	}
}

func TestPlanRejectsExistingComparisonWithoutLockingOrWriting(t *testing.T) {
	t.Setenv(config.EnvConfig, filepath.Join(t.TempDir(), "config.yaml"))
	store := saved(t)
	before, err := store.Load(savedComparisonName)
	require.NoError(t, err)

	err = execute(t, "run", savedComparisonName, "--dry-run", "--retry-failed")

	require.ErrorContains(t, err, "already exists: --dry-run requires a new name")
	after, err := store.Load(savedComparisonName)
	require.NoError(t, err)
	assert.Equal(t, before, after)
	assert.NoFileExists(t, filepath.Join(store.Root, "demo.lock"))
}

func TestPlanTextShowsWhatWouldRun(t *testing.T) {
	const agentName = "try"
	var stdout bytes.Buffer
	plan := comparisonPlan{
		Name: "plan", Source: "/repo", Tries: 2, Parallel: 1,
		Candidates: []plannedCandidate{
			{ID: "try-1", Agent: agentName, Try: 1, Provider: "local", Workspace: "cmp-plan-try-1"},
			{
				ID:        "try-2",
				Agent:     agentName,
				Try:       2,
				Provider:  "remote",
				Workspace: "cmp-plan-try-2",
			},
		},
	}

	require.NoError(t, plan.print(&stdout))
	assert.Equal(t, `Comparison: plan
Source: "/repo"
Tries: 2
Tests configured: false
Parallel: 1
  try-1: agent=try try=1 provider="local" workspace=cmp-plan-try-1
  try-2: agent=try try=2 provider="remote" workspace=cmp-plan-try-2
`, stdout.String())
}
