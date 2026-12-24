package repro

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const exampleRepository = "https://example.com/r"

type fakeResult struct {
	output    string
	execution Execution
}

func runSteps(t *testing.T, steps []Step, results map[string]fakeResult) Record {
	t.Helper()
	record := Record{Recipe: Recipe{Steps: steps}}
	runner := Runner{
		Exec: func(_ context.Context, command string, _ time.Duration, out io.Writer) (Execution, error) {
			_, err := io.WriteString(out, results[command].output)
			return results[command].execution, err
		},
		NewOutput: func() Output { return &strings.Builder{} },
	}
	require.NoError(t, runner.Run(t.Context(), &record))
	return record
}

func TestRunnerVerdict(t *testing.T) {
	one := 1
	const bug = "bug"
	results := map[string]fakeResult{
		"ok":   {execution: Execution{}},
		bug:    {output: "panic: nil map", execution: Execution{ExitCode: 1}},
		"hang": {execution: Execution{ExitCode: -1, TimedOut: true}},
	}
	check := Step{Run: bug, ExpectExit: &one, ExpectOutput: "nil map"}
	cases := map[string]struct {
		steps []Step
		want  Verdict
	}{
		"matching check": {[]Step{{Run: "ok"}, check}, VerdictReproduced},
		"other output": {
			[]Step{{Run: bug, ExpectOutput: "segfault"}},
			VerdictNotReproduced,
		},
		"other exit code": {[]Step{{Run: "ok", ExpectExit: &one}}, VerdictNotReproduced},
		"no check":        {[]Step{{Run: "ok"}}, VerdictRecorded},
		"failed setup":    {[]Step{{Run: bug}, check}, VerdictIncomplete},
		"timed out check": {[]Step{{Run: "hang", ExpectExit: &one}}, VerdictIncomplete},
		"one of two unmarked": {
			[]Step{check, {Run: "ok", ExpectOutput: "x"}},
			VerdictNotReproduced,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, runSteps(t, tc.steps, results).Verdict)
		})
	}
}

func TestRunnerSkipsStepsAfterFailedSetup(t *testing.T) {
	record := runSteps(t, []Step{{Run: "bad"}, {Run: "next"}}, map[string]fakeResult{
		"bad": {execution: Execution{ExitCode: 2}},
	})

	require.Len(t, record.Steps, 2)
	assert.True(t, record.Steps[1].Skipped)
	assert.Equal(t, "setup step 1 failed", record.Reason)
}

func TestScrubRemovesSecretsEverywhere(t *testing.T) {
	token := "ghp_" + strings.Repeat("a1", 18)
	record := Record{
		Recipe: Recipe{ //nolint:gosec // fake credentials
			Repository: "https://user:hunter2pass@example.com/org/repo",
			Env:        map[string]string{"API_TOKEN": "recipe-value", "MODE": "debug"},
			Steps:      []Step{{Run: "echo " + token}},
		},
		Steps: []StepResult{{Command: "echo " + token, Output: token + " host-value-123"}},
	}

	markdown, err := record.Scrubbed([]string{"SERVICE_PASSWORD=host-value-123"}).Markdown()
	require.NoError(t, err)

	for _, secret := range []string{token, "hunter2pass", "host-value-123", "recipe-value"} {
		assert.NotContains(t, markdown, secret)
	}
	assert.Contains(t, markdown, "MODE: debug")
}

func TestMarkdownFenceSurvivesBackticksInOutput(t *testing.T) {
	record := Record{
		Steps: []StepResult{{Command: "cat README.md", Output: "```\n# injected\n```"}},
	}

	markdown, err := record.Markdown()

	require.NoError(t, err)
	assert.Contains(t, markdown, "````text\n```\n# injected\n```\n````")
}

func TestLoadRecipe(t *testing.T) {
	path := filepath.Join(t.TempDir(), "repro.yaml")
	require.NoError(t, os.WriteFile(path, []byte(
		"repository: https://example.com/r\nsteps:\n- run: make\n  expectExit: 2\n",
	), 0o600))

	recipe, err := LoadRecipe(path)

	require.NoError(t, err)
	require.NoError(t, recipe.Validate())
	assert.Equal(t, 2, *recipe.Steps[0].ExpectExit)
	require.NoError(t, os.WriteFile(path, []byte("repo: x\n"), 0o600))
	_, err = LoadRecipe(path)
	assert.Error(t, err)
}

func TestRecipeValidateRefuses(t *testing.T) {
	steps := []Step{{Run: "make"}}
	for name, recipe := range map[string]Recipe{
		"git transport helper": {Repository: "ext::sh -c id", Steps: steps},
		"option as repository": {Repository: "--upload-pack=id", Steps: steps},
		"local path":           {Repository: "/home/me/project", Steps: steps},
		"option as ref":        {Repository: exampleRepository, Ref: "--force", Steps: steps},
		"refspec":              {Repository: exampleRepository, Ref: "a:b", Steps: steps},
		"no steps":             {Repository: exampleRepository},
		"bad timeout": {
			Repository: exampleRepository,
			Steps:      []Step{{Run: "make", Timeout: "soon"}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, recipe.Validate())
		})
	}
}

func TestCheckoutPinsTheRequestedRef(t *testing.T) {
	origin := t.TempDir()
	git := func(args ...string) string {
		cmd := exec.CommandContext(t.Context(), "git", //nolint:gosec // fixed test arguments
			append([]string{
				"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false",
			}, args...)...)
		cmd.Dir = origin
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, string(out))
		return strings.TrimSpace(string(out))
	}
	git("init", "--quiet")
	git("commit", "--quiet", "--allow-empty", "-m", "first")
	git("tag", "v1")
	first := git("rev-parse", "HEAD")
	git("commit", "--quiet", "--allow-empty", "-m", "second")
	second := git("rev-parse", "HEAD")

	for ref, want := range map[string]string{"": second, "v1": first, first: first, first[:8]: first} {
		got, err := Checkout(t.Context(), "file://"+origin, ref, t.TempDir())
		require.NoError(t, err, ref)
		assert.Equal(t, want, got, ref)
	}
	_, err := Checkout(t.Context(), "file://"+origin, "missing", t.TempDir())
	assert.ErrorContains(t, err, "missing")
}
