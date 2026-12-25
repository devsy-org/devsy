package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

const (
	plannerBaseSHA = "0123456789abcdef0123456789abcdef01234567"
	plannerRepo    = "devsy-org/devsy"
	plannerPR      = "42"
	plannerLabel   = "up-provider-podman-rootless-exec"
	plannerEdited  = "ubuntu-24.04/" + plannerLabel
	workflowFile   = ".github/workflows/pr-ci.yml"
	selectFile     = "hack/ci/select.go"
	cannotCompare  = "cannot compare"
)

var errPlannerFake = errors.New("fake failure")

// plannerRunner answers the gh and git calls the planner makes and records
// them, so no test needs the network.
type plannerRunner struct {
	labels   string
	labelErr error
	baseYAML string
	gitErr   error
	calls    []string
}

func (r *plannerRunner) Run(_ context.Context, spec commandSpec) error {
	r.calls = append(r.calls, spec.Name+" "+strings.Join(spec.Args, " "))
	if spec.Name == "gh" {
		if r.labelErr != nil {
			return r.labelErr
		}
		_, _ = spec.Stdout.Write([]byte(r.labels))
		return nil
	}
	if r.gitErr != nil {
		return r.gitErr
	}
	if spec.Args[0] == "show" {
		_, _ = spec.Stdout.Write([]byte(r.baseYAML))
	}
	return nil
}

func (r *plannerRunner) called(prefix string) bool {
	for _, c := range r.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

func plannerSuites(t *testing.T, m *Manifest, opts selectionOptions) []string {
	t.Helper()
	var labels []string
	for _, group := range []string{groupUnprivileged, groupIntegration, groupMicrosandbox} {
		for _, s := range selectSuites(m, group, opts) {
			labels = append(labels, s.Runner+"/"+s.Label)
		}
	}
	return labels
}

func allSuiteLabels(m *Manifest) []string {
	var labels []string
	for _, s := range m.E2E.Suites {
		if isE2EGroup(s.Group) {
			labels = append(labels, s.Runner+"/"+s.Label)
		}
	}
	return labels
}

func isE2EGroup(group string) bool {
	return group == groupUnprivileged || group == groupIntegration || group == groupMicrosandbox
}

func smokeSuiteLabels(m *Manifest) []string {
	var labels []string
	for _, s := range m.E2E.Suites {
		if s.PRSmoke {
			labels = append(labels, s.Runner+"/"+s.Label)
		}
	}
	return labels
}

func prOptions(files ...string) selectionOptions {
	return selectionOptions{secretAvailable: true, mode: selectionModePR, changedFiles: files}
}

func TestSelectionByPathClass(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)
	smoke := smokeSuiteLabels(m)
	full := allSuiteLabels(m)
	require.Len(t, smoke, 13)
	require.Greater(t, len(full), 60)

	for _, file := range []string{
		workflowFile,
		".github/actions/setup/action.yml",
		selectFile,
		"hack/ci/matrix.go",
		"hack/ci/select_base.go",
		"hack/ci/README.md",
		"hack/ci/suites.yaml",
	} {
		require.ElementsMatch(t, smoke, plannerSuites(t, m, prOptions(file)), file)
	}
	for _, file := range []string{
		selectionGoMod,
		"go.sum",
		".goreleaser.yml",
		"e2e/framework/docker.go",
		"e2e/cmd/devsy-ci/main.go",
		"e2e/e2e_test.go",
	} {
		require.ElementsMatch(t, full, plannerSuites(t, m, prOptions(file)), file)
	}
	require.ElementsMatch(
		t, full, plannerSuites(t, m, prOptions(workflowFile, selectionGoMod)),
		"a full-run file next to a CI file runs everything",
	)
	require.ElementsMatch(
		t, full,
		plannerSuites(t, m, selectionOptions{secretAvailable: true, mode: selectionModeFull}),
		"main pushes, the nightly and manual runs run everything",
	)
}

func TestFullRunLabelAndEditedSuitesWidenSmoke(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)
	smoke := smokeSuiteLabels(m)
	require.NotContains(t, smoke, plannerEdited)

	opts := prOptions("hack/ci/suites.yaml")
	for _, s := range m.E2E.Suites {
		if s.Runner+"/"+s.Label == plannerEdited {
			opts.editedSuites = map[string]bool{suiteKey(s): true}
		}
	}
	require.Len(t, opts.editedSuites, 1)
	want := append(append([]string{}, smoke...), plannerEdited)
	require.ElementsMatch(t, want, plannerSuites(t, m, opts))

	opts = prOptions(workflowFile)
	opts.fullRun = true
	require.ElementsMatch(t, allSuiteLabels(m), plannerSuites(t, m, opts))
}

func TestBuildMatrixFollowsSmokeAndFullSelection(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)

	smoke := buildMatrixEntries(m, prOptions(workflowFile))
	require.Len(
		t,
		smoke,
		3,
		"linux for every suite, darwin for the CI code, windows for the wsl suite",
	)
	require.Equal(t, osLinux, smoke[0].OS)
	require.Equal(t, osDarwin, smoke[1].OS)
	require.Equal(t, osWindows, smoke[2].OS)

	product := buildMatrixEntries(m, prOptions("cmd/root.go"))
	require.Len(t, product, 2, "a product change does not build darwin")

	require.Len(t, buildMatrixEntries(m, prOptions(selectionGoMod)), 3)
	opts := prOptions(workflowFile)
	opts.fullRun = true
	require.Len(t, buildMatrixEntries(m, opts), 3)
}

func TestSelectionPathsAreCoveredByComponentFullRun(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)
	components, err := LoadComponents()
	require.NoError(t, err)
	paths := append(append([]string{}, m.Selection.FullRunPaths...), m.Selection.SmokeRunPaths...)
	for _, p := range paths {
		require.Contains(t, components.FullRun, p)
	}
	require.Contains(t, m.Selection.SmokeRunPaths, "hack/ci/**",
		"planner edits run the smoke suites, and full_run runs the planner tests")
}

func TestPlannerRunsEverythingWhenItCannotReadGitHub(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)
	base := plannerBaseManifest(t, "")
	pr := pullRequestRef{Repo: plannerRepo, Number: plannerPR, BaseSHA: plannerBaseSHA}
	cases := map[string]struct {
		runner *plannerRunner
		pr     pullRequestRef
		want   string
	}{
		"label": {&plannerRunner{labels: "bug\nfull-e2e\n"}, pr, "full-e2e label"},
		"label error": {
			&plannerRunner{labelErr: errPlannerFake},
			pr,
			"cannot read the pull request labels",
		},
		"no repository": {&plannerRunner{}, pullRequestRef{Number: plannerPR}, "no repository"},
		"fetch error": {
			&plannerRunner{baseYAML: base, gitErr: errPlannerFake},
			pr,
			cannotCompare,
		},
		"bad base": {
			&plannerRunner{baseYAML: base},
			pullRequestRef{Repo: plannerRepo, BaseSHA: "x"},
			cannotCompare,
		},
		"bad manifest": {&plannerRunner{baseYAML: "unit: ["}, pr, cannotCompare},
	}
	for name, c := range cases {
		var stderr bytes.Buffer
		opts := prOptions(suitesManifestPath)
		opts.pr = c.pr
		got := pullPlanner{runner: c.runner, stderr: &stderr}.widen(context.Background(), m, opts)
		require.True(t, got.fullRun, name)
		require.Contains(t, stderr.String(), c.want, name)
		require.ElementsMatch(t, allSuiteLabels(m), plannerSuites(t, m, got), name)
	}
}

func TestSuccessRejectsSkippingAPinnedPullRequestPlan(t *testing.T) {
	t.Parallel()
	needs := func(mode, matrix string) map[string]neededJob {
		return map[string]neededJob{
			changesJob: {
				Result:  resultSuccess,
				Outputs: map[string]string{goOutput: outputFalse, modeOutput: mode},
			},
			"plan": {
				Result:  resultSuccess,
				Outputs: map[string]string{groupIntegration: matrix},
			},
		}
	}
	const selected = `{"include":[{"name":"x"}]}`
	const none = `{"include":[]}`
	require.False(t, matrixSkipAllowed(needs(selectionModePR, selected), groupIntegration, false),
		"a pull request runs what its pinned plan selected, whatever the live Go filter says")
	require.True(t, matrixSkipAllowed(needs(selectionModePR, none), groupIntegration, false))
	require.True(t, matrixSkipAllowed(needs(selectionModeFull, selected), groupIntegration, false),
		"a light push still skips")
	require.True(t, matrixSkipAllowed(needs("", selected), groupIntegration, false))
	require.False(t, matrixSkipAllowed(needs(selectionModeFull, selected), groupIntegration, true))
}

func TestChangedFilesFileKeepsGitQuotedNames(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "changes")
	names := "e2e/framework/\u00fcber.go\x00docs/a\nb.md\x00"
	require.NoError(t, os.WriteFile(path, []byte(names), 0o600))

	files, err := readMatrixChangedFiles(path)

	require.NoError(t, err)
	require.Equal(t, []string{"e2e/framework/\u00fcber.go", "docs/a\nb.md"}, files)
	require.ElementsMatch(t, allSuiteLabels(m), plannerSuites(t, m, prOptions(files...)),
		"a non-ASCII path under a full-run glob still runs every suite")

	require.NoError(t, os.WriteFile(path, []byte("a.go\r\nb.go\n\n"), 0o600))
	files, err = readMatrixChangedFiles(path)
	require.NoError(t, err)
	require.Equal(t, []string{"a.go", "b.go"}, files)
}

func TestReorderedPathGlobsAreNotAnEdit(t *testing.T) {
	t.Parallel()
	head, err := LoadManifest()
	require.NoError(t, err)
	base, err := LoadManifest()
	require.NoError(t, err)
	reordered := 0
	for i, s := range base.E2E.Suites {
		if len(s.Paths) > 1 {
			base.E2E.Suites[i].Paths = slices.Clone(s.Paths)
			slices.Reverse(base.E2E.Suites[i].Paths)
			reordered++
		}
	}
	require.Positive(t, reordered)
	require.Empty(t, editedSuites(base, head))

	base.E2E.Suites = base.E2E.Suites[1:]
	require.Len(t, editedSuites(base, head), 1, "a suite missing from the base is an edit")
}

func TestPlanJobPinsTheChangedPathsAndPullRequestE2EFollowsThePlan(t *testing.T) {
	t.Parallel()
	raw, err := readWorkflow()
	require.NoError(t, err)
	plan := raw[strings.Index(raw, "\n  plan:\n"):strings.Index(raw, "\n  precommit:\n")]
	require.Contains(t, plan, "fetch-depth: 2")
	require.Contains(t, plan, `git diff --name-only -z --no-renames "$base" HEAD`)
	require.NotContains(
		t,
		plan,
		"CHANGED_FILES_JSON",
		"the live pull request file list changes between reruns",
	)
	require.NotContains(t, raw, "changed_files", "nothing reads the live file list any more")
	for _, group := range []string{matrixBuildGroup, groupUnprivileged, groupIntegration, groupMicrosandbox} {
		require.Contains(
			t, raw,
			"if: (needs.changes.outputs.mode == 'pr' || needs.changes.outputs.go == 'true') && "+
				"needs.plan.outputs."+group+" != '{\"include\":[]}'",
		)
	}
}

func TestPlannerKeepsSmokeWithoutLabelAndManifestEdit(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)
	runner := &plannerRunner{labels: "bug\n"}
	opts := prOptions(workflowFile)
	opts.pr = pullRequestRef{Repo: plannerRepo, Number: plannerPR, BaseSHA: plannerBaseSHA}

	got := pullPlanner{runner: runner, stderr: &bytes.Buffer{}}.widen(context.Background(), m, opts)

	require.False(t, got.fullRun)
	require.Empty(t, got.editedSuites)
	require.False(t, runner.called("git"), "the base is not read when the manifest is untouched")
	require.Contains(t, runner.calls[0], "repos/devsy-org/devsy/issues/42/labels")
	require.ElementsMatch(t, smokeSuiteLabels(m), plannerSuites(t, m, got))
}

func TestPlannerSelectsTheSuiteWhoseManifestEntryChanged(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)
	changed := plannerBaseManifest(t, plannerLabel)
	runner := &plannerRunner{labels: "", baseYAML: changed}
	opts := prOptions(suitesManifestPath)
	opts.pr = pullRequestRef{Repo: plannerRepo, Number: plannerPR, BaseSHA: plannerBaseSHA}

	got := pullPlanner{runner: runner, stderr: &bytes.Buffer{}}.widen(context.Background(), m, opts)

	require.False(t, got.fullRun)
	require.True(t, runner.called("git fetch --no-tags --depth=1 origin "+plannerBaseSHA))
	require.True(t, runner.called("git show "+plannerBaseSHA+":"+suitesManifestPath))
	require.ElementsMatch(
		t, append(smokeSuiteLabels(m), plannerEdited), plannerSuites(t, m, got),
	)
}

func TestPlannerSelectsNothingExtraWhenTheManifestIsUnchanged(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)
	runner := &plannerRunner{baseYAML: plannerBaseManifest(t, "")}
	opts := prOptions(suitesManifestPath)
	opts.pr = pullRequestRef{Repo: plannerRepo, Number: plannerPR, BaseSHA: plannerBaseSHA}

	got := pullPlanner{runner: runner, stderr: &bytes.Buffer{}}.widen(context.Background(), m, opts)

	require.Empty(t, got.editedSuites)
	require.ElementsMatch(t, smokeSuiteLabels(m), plannerSuites(t, m, got))
}

func TestPlannerOnlyActsOnPullRequests(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)
	runner := &plannerRunner{labelErr: errPlannerFake}
	opts := selectionOptions{mode: selectionModeFull, pr: pullRequestRef{Number: plannerPR}}

	got := pullPlanner{runner: runner, stderr: &bytes.Buffer{}}.widen(context.Background(), m, opts)

	require.False(t, got.fullRun)
	require.Empty(t, runner.calls)
}

func TestEditedSuitesSeesGroupDefaultChanges(t *testing.T) {
	t.Parallel()
	head, err := LoadManifest()
	require.NoError(t, err)
	raw, err := os.ReadFile("suites.yaml")
	require.NoError(t, err)
	base, err := ParseManifest(
		[]byte(strings.Replace(string(raw), "flake_attempts: 1", "flake_attempts: 2", 1)),
	)
	require.NoError(t, err)

	edited := editedSuites(base, head)

	require.NotEmpty(t, edited)
	require.Less(t, len(edited), len(head.E2E.Suites))
	for key := range edited {
		require.True(t, strings.HasPrefix(key, groupUnprivileged+"/"), key)
	}
}

func TestMatrixCLIReadsLabelsAndBaseThroughTheRunner(t *testing.T) {
	t.Parallel()
	changes := filepath.Join(t.TempDir(), "changes")
	require.NoError(t, os.WriteFile(changes, []byte(".github/workflows/pr-ci.yml\n"), 0o600))
	args := []string{
		"--mode=pr",
		"--secret-available=true",
		"--changed-files",
		changes,
		"--repo",
		plannerRepo,
		"--pr-number",
		plannerPR,
		"--base-sha",
		plannerBaseSHA,
		"--group",
		"integration",
	}

	var out, errOut bytes.Buffer
	runner := &plannerRunner{labels: "full-e2e\n"}
	require.Equal(t, 0, matrixWith(runner, args, &out, &errOut), errOut.String())
	labelled := strings.Count(out.String(), "\"name\"")

	out.Reset()
	require.Equal(t, 0, matrixWith(&plannerRunner{}, args, &out, &errOut), errOut.String())
	plain := strings.Count(out.String(), "\"name\"")

	require.Greater(t, labelled, plain)
	require.Contains(t, errOut.String(), "full-e2e label")
}

// plannerBaseManifest returns the repository manifest as the base commit had
// it. A non-empty suite label gives that suite another job timeout in the copy.
func plannerBaseManifest(t *testing.T, label string) string {
	t.Helper()
	raw, err := os.ReadFile("suites.yaml")
	require.NoError(t, err)
	data := string(raw)
	if label == "" {
		return data
	}
	lines := strings.Split(data, "\n")
	for i, line := range lines {
		if strings.Contains(line, "label: "+label+",") ||
			strings.Contains(line, "label: "+label+" ") {
			require.Contains(t, line, "job_timeout_minutes: 20")
			lines[i] = strings.Replace(
				line,
				"job_timeout_minutes: 20",
				"job_timeout_minutes: 77",
				1,
			)
			return strings.Join(lines, "\n")
		}
	}
	t.Fatalf("suite %s not found in suites.yaml", label)
	return ""
}

func TestUnclaimedGoCodeRunsTheSmokeSuites(t *testing.T) {
	t.Parallel()
	m, err := LoadManifest()
	require.NoError(t, err)

	_, core := selectionOptions{
		mode: selectionModePR, changedFiles: []string{"internal/core/anything.go"},
	}.scope(m)
	require.True(t, core)

	for _, file := range []string{"internal/core/anything_test.go", "sites/docs/page.mdx"} {
		_, core = selectionOptions{mode: selectionModePR, changedFiles: []string{file}}.scope(m)
		require.False(t, core, file)
	}
}
