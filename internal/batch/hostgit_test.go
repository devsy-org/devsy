package batch

import (
	"errors"
	"os/exec"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGitFailureIsAMessageNotAnExitCode(t *testing.T) {
	_, err := hostGit{}.output(t.Context(), gitCall{dir: t.TempDir()}, "rev-parse", "--show-toplevel")
	require.Error(t, err)
	_, passesThrough := errors.AsType[*exec.ExitError](err)
	assert.False(t, passesThrough)
	assert.Contains(t, err.Error(), "git rev-parse: exit status 128")
	assert.Contains(t, err.Error(), "not a git repository")
}
