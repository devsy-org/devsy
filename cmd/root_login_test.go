package cmd

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoginIsATopLevelCommand(t *testing.T) {
	rootCmd, _ := BuildRoot()

	found, _, err := rootCmd.Find([]string{"login"})

	require.NoError(t, err)
	assert.Equal(t, "login", found.Name())
	assert.Equal(t, "login", topLevelCommand(found))
	assert.NotNil(t, found.Flags().Lookup("org"))
	assert.Contains(t, found.Long, "Accounts come by invite")
}
