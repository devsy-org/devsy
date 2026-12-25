package compare

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/compare"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func saved(t *testing.T, candidates ...*compare.Candidate) compare.Store {
	t.Helper()
	t.Setenv("DEVSY_HOME", t.TempDir())
	store, err := OpenStore(&flags.GlobalFlags{})
	require.NoError(t, err)
	require.NoError(t, store.Save(&compare.Comparison{
		Name: "demo", Candidates: candidates,
		Options: compare.Options{Parallel: 3, Timeout: compare.DefaultTimeout},
	}))
	return store
}

func execute(t *testing.T, args ...string) error {
	t.Helper()
	cmd := NewCompareCmd(&flags.GlobalFlags{ResultFormat: "plain"})
	cmd.SetArgs(args)
	cmd.SilenceErrors, cmd.SilenceUsage = true, true
	return cmd.ExecuteContext(t.Context())
}

func TestResumeRefusesFlagsThatDescribeTheTask(t *testing.T) {
	saved(t)

	err := execute(t, "run", "demo", "--task", "other", "--tries", "2", "--parallel", "1")

	require.ErrorContains(t, err, "already exists")
	require.ErrorContains(t, err, "--task")
	require.ErrorContains(t, err, "--tries")
	assert.NotContains(t, err.Error(), "--parallel")
}

func TestDeleteKeepsUnkeptChangesUnlessForced(t *testing.T) {
	store := saved(t, &compare.Candidate{ID: "a", Files: 1, State: compare.StateChanged})

	err := execute(t, "delete", "demo")

	require.ErrorContains(t, err, "none was kept")
	_, err = store.Load("demo")
	assert.NoError(t, err)
}

func TestRunRejectsATaskGivenTwice(t *testing.T) {
	t.Setenv("DEVSY_HOME", t.TempDir())

	err := execute(t, "run", "new", "--task", "a", "--task-file", "b", "--agent", "claude")

	assert.ErrorContains(t, err, "not both")
}

func TestCancelWithoutARunSaysSo(t *testing.T) {
	saved(t)

	assert.NoError(t, execute(t, "cancel", "demo"))
}

func TestUnknownCandidateNamesTheOnesThatExist(t *testing.T) {
	saved(t, &compare.Candidate{ID: "a"}, &compare.Candidate{ID: "b"})

	require.ErrorContains(t, execute(t, "diff", "demo", "z"), "a, b")
	assert.ErrorContains(t, execute(t, "keep", "demo", "a"), "no saved change")
}
