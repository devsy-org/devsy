package cmd

import (
	"errors"
	"fmt"
	"testing"

	"github.com/devsy-org/devsy/internal/clierr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestHintWorkspaceCommand(t *testing.T) {
	root, _ := BuildRoot()
	unknown := func(name string) error {
		return fmt.Errorf("unknown command %q for %q\n\nDid you mean this?\n\tci\n", name, "devsy")
	}

	for typed, want := range map[string]string{
		"up":   "devsy workspace up",
		"ssh":  "devsy workspace ssh",
		"stop": "devsy workspace stop",
		"ls":   "devsy workspace list",
	} {
		var cliErr *clierr.CLIError
		require.ErrorAs(t, hintWorkspaceCommand(root, unknown(typed)), &cliErr, typed)
		assert.Equal(t, "Run '"+want+"' instead.", cliErr.Hint)
		assert.NotContains(t, cliErr.Message, "Did you mean")
	}

	for _, err := range []error{unknown("upp"), errors.New("boom")} {
		assert.Same(t, err, hintWorkspaceCommand(root, err))
	}
	assert.NoError(t, hintWorkspaceCommand(root, nil))
}
