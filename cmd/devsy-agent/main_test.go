package main

import (
	"io"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMissingCommandsSayWhereToRunThem(t *testing.T) {
	for _, args := range [][]string{
		{"workspace", "up", ".", "--ide", "none"},
		{"provider"},
		{"internal", "agent", "workspace", "up", "--workspace-info", "x"},
		{"internal", "agent", "daemon"},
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
		{"internal", "ssh-server"},
		{"internal", "agent", "container", "setup"},
		{"internal", "agent", "workspace", "setup-gpg"},
		{"internal", "agent", "workspace", "install-dotfiles"},
		{"internal", "agent", "git-credentials"},
		{"internal", "agent", "docker-credentials"},
		{"internal", "agent", "git-ssh-signature"},
	} {
		rootCmd, _ := buildRoot()

		found, _, err := rootCmd.Find(path)

		require.NoError(t, err, path)
		assert.Equal(t, path[len(path)-1], found.Name())
	}
}
