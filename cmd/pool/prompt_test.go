package pool

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSpoolPromptWritesStdinToAPrivateFile(t *testing.T) {
	path, remove, err := spoolPrompt(strings.NewReader("do the thing"))
	require.NoError(t, err)
	data, err := os.ReadFile(path) // #nosec G304 -- the path this test just made.
	require.NoError(t, err)
	require.Equal(t, "do the thing", string(data))
	remove()
	require.NoFileExists(t, path)
}

func TestSpoolPromptRefusesMoreThanTheLimit(t *testing.T) {
	_, _, err := spoolPrompt(strings.NewReader(strings.Repeat("a", maxStdinPrompt+1)))
	require.Error(t, err)
}
