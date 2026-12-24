package cmd

import (
	"testing"

	"github.com/devsy-org/devsy/cmd/cliruntime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLogoutIsATopLevelCommand(t *testing.T) {
	rootCmd, _ := BuildRoot()

	found, _, err := rootCmd.Find([]string{"logout"})

	require.NoError(t, err)
	assert.Equal(t, "logout", found.Name())
	assert.Equal(t, "logout", cliruntime.TopLevelCommand(found))
}
