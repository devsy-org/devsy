package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/docker"
	devcconfig "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/require"
)

func TestApplyLifecycleEnvironment(t *testing.T) {
	const (
		mode           = "MODE"
		containerValue = "container"
	)
	remote, empty, remoteOnly := "remote", "", "remote-only"
	result := &devcconfig.Result{MergedConfig: &devcconfig.MergedDevContainerConfig{}}
	result.MergedConfig.RemoteEnv = map[string]*string{
		mode:          &remote,
		"EMPTY":       &empty,
		"REMOTE_ONLY": &remoteOnly,
		"NULL_VALUE":  nil,
	}
	result.MergedConfig.ContainerEnv = map[string]string{
		mode:             containerValue,
		"EMPTY":          containerValue,
		"CONTAINER_ONLY": "container-only",
		"NULL_VALUE":     "container-null",
	}
	helper := &docker.DockerHelper{DockerCommand: filepath.Join(t.TempDir(), "docker")}
	args, cleanup := helper.PrivateEnvArgs(buildApplyEnvArgs(result))
	defer cleanup()
	require.Len(t, args, 2)
	require.Equal(t, "--env-file", args[0])
	content, err := os.ReadFile(args[1])
	require.NoError(t, err)
	require.ElementsMatch(t, []string{
		"MODE=remote",
		"EMPTY=",
		"CONTAINER_ONLY=container-only",
		"REMOTE_ONLY=remote-only",
	}, strings.Split(strings.TrimSuffix(string(content), "\n"), "\n"))
}
