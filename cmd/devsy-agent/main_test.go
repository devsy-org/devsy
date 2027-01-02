package main

import (
	"io"
	"testing"

	"github.com/devsy-org/devsy/cmd/cliruntime"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	workspaceName = "workspace"
	agentName     = "agent"
)

func TestMissingCommandsSayWhereToRunThem(t *testing.T) {
	for _, args := range [][]string{
		{workspaceName, "up", ".", "--ide", "none"},
		{"provider"},
		{cliruntime.InternalCommand, agentName, workspaceName, "up", "--workspace-info", "x"},
		{cliruntime.InternalCommand, agentName, "daemon"},
	} {
		rootCmd, _ := buildRoot()
		rootCmd.SetArgs(args)
		rootCmd.SetOut(io.Discard)

		err := rootCmd.Execute()

		require.Error(t, err, args)
		assert.Contains(t, err.Error(), "not available inside a workspace")
	}
}

func TestWorkspaceCommandsAreRegistered(t *testing.T) {
	for _, path := range [][]string{
		{"container", "info"},
		{cliruntime.InternalCommand, "ssh-server"},
		{cliruntime.InternalCommand, "terminal"},
		{cliruntime.InternalCommand, agentName, "container", "setup"},
		{cliruntime.InternalCommand, agentName, workspaceName, "setup-gpg"},
		{cliruntime.InternalCommand, agentName, workspaceName, "install-dotfiles"},
		{cliruntime.InternalCommand, agentName, "git-credentials"},
		{cliruntime.InternalCommand, agentName, "docker-credentials"},
		{cliruntime.InternalCommand, agentName, "git-ssh-signature"},
	} {
		rootCmd, _ := buildRoot()

		found, _, err := rootCmd.Find(path)

		require.NoError(t, err, path)
		assert.Equal(t, path[len(path)-1], found.Name())
	}
}
