package batch

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseReposFile(t *testing.T) {
	specs, err := ParseReposFile(strings.NewReader(
		"# services\n\nhttps://github.com/acme/api@release -- make test\ngithub.com/acme/web\n"))
	require.NoError(t, err)
	assert.Equal(t, []RepoSpec{
		{URL: "https://github.com/acme/api", Ref: "release", TestCommand: "make test"},
		{URL: "https://github.com/acme/web"},
	}, specs)
}

func TestParseRepoRejectsWhatCannotBePushed(t *testing.T) {
	for _, value := range []string{
		"", "--upload-pack=x", "github.com/acme/api@pull/1/head",
		"github.com/acme/api@subpath:services",
	} {
		_, err := ParseRepo(value)
		assert.Error(t, err, value)
	}
}

func TestNewChecksItsInput(t *testing.T) {
	spec := RepoSpec{URL: "https://github.com/acme/" + strings.Repeat("long", 20)}
	b, err := New("a-rather-long-batch-name-for-a-test", options("true"), []RepoSpec{spec})
	require.NoError(t, err)
	assert.LessOrEqual(t, len(b.Repos[0].Workspace), 48)

	_, err = New("twice", options("true"), []RepoSpec{spec, spec})
	require.ErrorContains(t, err, "twice")
	_, err = New("Bad Name", options("true"), []RepoSpec{spec})
	require.Error(t, err)
	_, err = New("empty", options(""), []RepoSpec{spec})
	require.Error(t, err)
}

func TestGitHubRepositories(t *testing.T) {
	for _, repo := range []string{
		"https://github.com/acme/api", "https://github.com/acme/api.git",
		"git@github.com:acme/api.git", "ssh://git@github.com/acme/api",
	} {
		assert.True(t, GitHubCLI{}.Supports(repo), repo)
		assert.Equal(t, "github.com/acme/api", slugOf(repo))
	}
	assert.False(t, GitHubCLI{}.Supports("https://gitlab.com/acme/api"))
	assert.False(t, GitHubCLI{}.Supports("https://evil.example/github.com/acme/api"))
}

func TestParsePullRequestChecks(t *testing.T) {
	tests := map[string]ChecksState{
		`[]`: ChecksNone,
		`[{"status":"COMPLETED","conclusion":"SUCCESS"},{"state":"SUCCESS"}]`:      ChecksPassing,
		`[{"status":"IN_PROGRESS"},{"state":"SUCCESS"}]`:                           ChecksPending,
		`[{"status":"IN_PROGRESS"},{"status":"COMPLETED","conclusion":"FAILURE"}]`: ChecksFailing,
	}
	for rollup, want := range tests {
		state, err := parsePullRequest(
			[]byte(`{"state":"OPEN","statusCheckRollup":` + rollup + `}`),
		)
		require.NoError(t, err)
		assert.Equal(t, want, state.Checks, rollup)
	}
}

func TestPrintableRemovesTerminalControls(t *testing.T) {
	assert.Equal(t, "a?[31mb?c?\n\td", Printable("a\x1b[31mb\rc\u202e\n\td"))
}
