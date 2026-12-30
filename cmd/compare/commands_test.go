package compare

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/internal/compare"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const savedComparisonName = "demo"

func saved(t *testing.T, candidates ...*compare.Candidate) compare.Store {
	t.Helper()
	t.Setenv("DEVSY_HOME", t.TempDir())
	store, err := OpenStore(&flags.GlobalFlags{})
	require.NoError(t, err)
	require.NoError(t, store.Save(&compare.Comparison{
		Name: savedComparisonName, Candidates: candidates,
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

func TestCandidateTreeGuard(t *testing.T) {
	const flag = "--require-tree="
	previous, current := strings.Repeat("a", 40), strings.Repeat("b", 40)
	for _, command := range []string{"diff", "keep"} {
		t.Run(command, func(t *testing.T) {
			candidate := &compare.Candidate{ID: "mine", Tree: current, Files: 1}
			store := saved(t, candidate)
			run := func(tree string) error { return execute(t, command, savedComparisonName, "mine", flag+tree) }
			require.ErrorContains(t, run(""), "full Git tree ID")
			require.ErrorContains(t, run(previous), "review it again")
			candidate.Unsaved = true
			require.NoError(
				t,
				store.Save(
					&compare.Comparison{
						Name:       savedComparisonName,
						Candidates: []*compare.Candidate{candidate},
					},
				),
			)
			require.ErrorContains(t, run(current), "review it again")
		})
	}
}

func TestResumeRefusesFlagsThatDescribeTheTask(t *testing.T) {
	saved(t)

	err := execute(
		t,
		"run",
		savedComparisonName,
		"--task",
		"other",
		"--tries",
		"2",
		"--parallel",
		"1",
		"--candidate-provider",
		"a=docker",
	)

	require.ErrorContains(t, err, "already exists")
	require.ErrorContains(t, err, "--task")
	require.ErrorContains(t, err, "--tries")
	require.ErrorContains(t, err, "--candidate-provider")
	assert.NotContains(t, err.Error(), "--parallel")
}

func TestStatusShowsProviderForEachTry(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	configFile := filepath.Join(home, "config.yaml")
	t.Setenv(config.EnvConfig, configFile)
	require.NoError(
		t,
		os.WriteFile(configFile, []byte(`contexts: {default: {defaultProvider: local}}`), 0o600),
	)
	pm := config.NewReadOnlyPathManager()
	for _, name := range []string{"local", "remote"} {
		providerDir, err := pm.ProviderDir("default", name)
		require.NoError(t, err)
		require.NoError(t, os.MkdirAll(providerDir, 0o700))
		manifest := []byte(`{"name":"` + name + `","exec":{"command":["true"]}}`)
		require.NoError(
			t,
			os.WriteFile(filepath.Join(providerDir, provider.ProviderConfigFile), manifest, 0o600),
		)
	}

	s, err := newSession(&flags.GlobalFlags{ResultFormat: "json"})
	require.NoError(t, err)
	c, err := compare.New("placement", compare.Options{
		Task: "task", Agents: []compare.Agent{{Name: "try", Command: "true"}},
		Tries: 3, Parallel: 1, Timeout: compare.DefaultTimeout,
	})
	require.NoError(t, err)
	cmd := runCmd{placements: []string{"try-2=remote", "try-3=remote"}}
	require.NoError(t, cmd.applyPlacements(c))
	require.NoError(t, s.resolvePlacements(c))
	require.NoError(t, s.store.Save(c))
	loaded, err := s.store.Load(c.Name)
	require.NoError(t, err)
	var out bytes.Buffer
	require.NoError(t, s.print(&out, loaded))
	var decoded compare.Comparison
	require.NoError(t, json.Unmarshal(out.Bytes(), &decoded))
	require.Len(t, decoded.Candidates, 3)
	assert.Equal(t, "local", decoded.Candidates[0].Provider)
	assert.Equal(t, "remote", decoded.Candidates[1].Provider)
	assert.Equal(t, "remote", decoded.Candidates[2].Provider)
}

func TestReviewHintRequiresSavedChangedTree(t *testing.T) {
	tree := strings.Repeat("a", 40)
	c := &compare.Comparison{Name: "demo name"}
	for _, tc := range []struct {
		name      string
		candidate compare.Candidate
		want      bool
	}{
		{"saved", compare.Candidate{ID: "a'b", State: compare.StateChanged, Tree: tree}, true},
		{"unsaved", compare.Candidate{ID: "a", State: compare.StateChanged, Tree: tree, Unsaved: true}, false},
		{"pending", compare.Candidate{ID: "a", State: compare.StatePending, Tree: tree}, false},
		{"missing", compare.Candidate{ID: "a", State: compare.StateChanged}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := session{context: "team"}
			got := s.hint(c, &tc.candidate)
			if tc.want {
				assert.Contains(
					t,
					got,
					`devsy agent compare diff 'demo name' 'a'"'"'b' --require-tree `+tree+" --context team",
				)
			} else {
				assert.NotContains(t, got, "--require-tree")
			}
			assert.NotContains(t, got, "compare keep")
		})
	}
}

func TestDeleteKeepsUnkeptChangesUnlessForced(t *testing.T) {
	store := saved(t, &compare.Candidate{ID: "a", Files: 1, State: compare.StateChanged})

	err := execute(t, "delete", savedComparisonName)

	require.ErrorContains(t, err, "none was kept")
	_, err = store.Load(savedComparisonName)
	assert.NoError(t, err)
}

func TestRunRejectsATaskGivenTwice(t *testing.T) {
	t.Setenv("DEVSY_HOME", t.TempDir())

	err := execute(t, "run", "new", "--task", "a", "--task-file", "b", "--agent", "claude")

	assert.ErrorContains(t, err, "not both")
}

func TestCancelWithoutARunSaysSo(t *testing.T) {
	saved(t)

	assert.NoError(t, execute(t, "stop", savedComparisonName))
}

func TestUnknownCandidateNamesTheOnesThatExist(t *testing.T) {
	saved(t, &compare.Candidate{ID: "a"}, &compare.Candidate{ID: "b"})

	require.ErrorContains(t, execute(t, "diff", savedComparisonName, "z"), "a, b")
	assert.ErrorContains(t, execute(t, "keep", savedComparisonName, "a"), "no saved change")
}
