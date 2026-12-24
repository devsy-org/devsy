package repro

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestFlagsBuildARecipe(t *testing.T) {
	cmd := &ReproCmd{
		Repository:    "https://example.com/org/repo.git",
		Run:           []string{"make deps", "make test"},
		Env:           []string{"MODE=a=b"},
		ExpectOutput:  "FAIL",
		ExpectExit:    2,
		hasExpectExit: true,
	}

	recipe, err := cmd.recipe(nil)

	require.NoError(t, err)
	assert.Equal(t, "a=b", recipe.Env["MODE"])
	assert.Nil(t, recipe.Steps[0].ExpectExit)
	assert.Equal(t, 2, *recipe.Steps[1].ExpectExit)
	assert.Equal(t, "FAIL", recipe.Steps[1].ExpectOutput)
}

func TestExpectationNeedsARunStep(t *testing.T) {
	cmd := &ReproCmd{Repository: "https://example.com/r", ExpectOutput: "x"}

	_, err := cmd.recipe(nil)

	assert.ErrorContains(t, err, "--run")
}

func TestChooseConfig(t *testing.T) {
	root := t.TempDir()
	write := func(name string) {
		path := filepath.Join(root, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o750))
		require.NoError(t, os.WriteFile(path, []byte("{}"), 0o600))
	}

	chosen, err := chooseConfig(root, "")
	require.NoError(t, err)
	assert.Empty(t, chosen)

	write(".devcontainer/go/devcontainer.json")
	chosen, err = chooseConfig(root, "")
	require.NoError(t, err)
	assert.Equal(t, ".devcontainer/go/devcontainer.json", chosen)

	write(".devcontainer/node/devcontainer.json")
	_, err = chooseConfig(root, "")
	require.ErrorContains(t, err, "--devcontainer")

	_, err = chooseConfig(root, "../outside.json")
	assert.Error(t, err)
}

func TestRepositoryName(t *testing.T) {
	for repository, want := range map[string]string{
		"https://example.com/org/repo.git": "repo",
		"git@example.com:repo":             "repo",
		"https://example.com/..":           "repository",
	} {
		assert.Equal(t, want, repositoryName(repository), repository)
	}
}
