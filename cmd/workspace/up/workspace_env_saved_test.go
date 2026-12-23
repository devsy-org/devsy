package up

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMergeSavedWorkspaceEnv(t *testing.T) {
	const kept, overridden, added = "KEEP=1", "OVERRIDE=new", "ADDED=2"
	saved := []string{kept, "OVERRIDE=old", "STORED=old", "CLEAR=old"}

	merged, keep, err := mergeSavedWorkspaceEnv(
		saved,
		[]string{overridden, "CLEAR=", added},
		[]string{"name=STORED"},
	)

	require.NoError(t, err)
	assert.Equal(t, []string{kept, overridden, "CLEAR=", added}, merged)
	assert.Equal(t, []string{kept, overridden, added}, keep)
}

func TestMergeSavedWorkspaceEnvRejectsRepeatedAssignment(t *testing.T) {
	_, _, err := mergeSavedWorkspaceEnv(nil, []string{"A=1", "A=2"}, nil)

	assert.ErrorContains(t, err, "assigned more than once")
}
