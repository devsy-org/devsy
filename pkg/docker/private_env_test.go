package docker

import (
	"os"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrivateEnvArgsMovesValuesToAnOwnerOnlyFile(t *testing.T) {
	const sub = "exec"
	helper := &DockerHelper{DockerCommand: "docker"}

	args, cleanup := helper.PrivateEnvArgs([]string{
		sub, "-i", "-e", "TOKEN=first", "-e", "MULTI=a\nb", "-e", "TOKEN=last", "--user", "u",
	})

	require.Len(t, args, 8)
	assert.Equal(
		t,
		[]string{sub, "-i", "--user", "u", "-e", "MULTI=a\nb", "--env-file"},
		args[:7],
	)
	content, err := os.ReadFile(args[7])
	require.NoError(t, err)
	assert.Equal(t, "TOKEN=last\n", string(content))
	info, err := os.Stat(args[7])
	require.NoError(t, err)
	assert.Zero(t, info.Mode().Perm()&0o077)

	cleanup()
	assert.NoFileExists(t, args[7])
}

func TestPrivateEnvArgsKeepsArgumentsForOtherCommands(t *testing.T) {
	helper := &DockerHelper{DockerCommand: "wrapper"}
	given := []string{"exec", "-e", "TOKEN=value"}

	args, cleanup := helper.PrivateEnvArgs(given)
	defer cleanup()

	assert.Equal(t, given, args)
}
