package main

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestAgentCanForwardForALimitedSandbox(t *testing.T) {
	root, _ := buildRoot()

	found, _, err := root.Find([]string{"internal", "vsock-forward"})

	require.NoError(t, err)
	require.Equal(t, "vsock-forward", found.Name())
}
