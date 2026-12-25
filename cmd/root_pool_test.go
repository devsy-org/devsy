package cmd

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/internal/exitcode"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestRootPoolUpRefusalLeavesHomeAbsent(t *testing.T) {
	home := filepath.Join(t.TempDir(), "missing-home")
	t.Setenv(config.EnvHome, home)
	t.Setenv(config.EnvDisableTelemetry, config.BoolTrue)
	t.Setenv("DOCKER_HOST", "ssh://example.test")
	t.Setenv("DOCKER_CONTEXT", "")
	original := os.Args
	t.Cleanup(func() { os.Args = original })
	os.Args = []string{devsy, "pool", "up"}

	root, _ := BuildRoot()
	root.SetArgs(os.Args[1:])
	require.EqualError(
		t,
		root.ExecuteContext(t.Context()),
		"a native Linux Docker daemon is required",
	)
	require.Equal(t, exitcode.Failure, run())
	_, err := os.Lstat(home)
	require.ErrorIs(t, err, os.ErrNotExist)
}
