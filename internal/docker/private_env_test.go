package docker

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPrivateEnvArgsMovesValuesToAnOwnerOnlyFile(t *testing.T) {
	const sub = "exec"
	helper := &DockerHelper{DockerCommand: filepath.Join(t.TempDir(), "docker")}

	args, cleanup := helper.PrivateEnvArgs([]string{
		sub,
		"-i",
		"-e",
		"TOKEN=first",
		"-e",
		"MULTI=a\nb",
		"-e",
		"PADDED=a ",
		"-e",
		"TOKEN=last",
		"--user",
		"u",
	})

	require.Len(t, args, 10)
	assert.Equal(
		t,
		[]string{sub, "-i", "--user", "u", "-e", "MULTI=a\nb", "-e", "PADDED=a ", "--env-file"},
		args[:9],
	)
	content, err := os.ReadFile(args[9])
	require.NoError(t, err)
	assert.Equal(t, "TOKEN=last\n", string(content))
	info, err := os.Stat(args[9])
	require.NoError(t, err)
	assert.Zero(t, info.Mode().Perm()&0o077)

	cleanup()
	assert.NoFileExists(t, args[9])
}

func TestPrivateEnvArgsKeepsArgumentsForOtherCommands(t *testing.T) {
	helper := &DockerHelper{DockerCommand: "wrapper"}
	given := []string{"exec", "-e", "TOKEN=value"}

	args, cleanup := helper.PrivateEnvArgs(given)
	defer cleanup()

	assert.Equal(t, given, args)
}
