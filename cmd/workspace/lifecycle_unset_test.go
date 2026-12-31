package workspace

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestUnsetBeforeExecutingPathWithEquals(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires a POSIX shell")
	}
	const literal = "a=b; * $HOME"
	if os.Getenv("DEVSY_UNSET_CHILD") == "1" {
		_, present := os.LookupEnv("PWD")
		require.False(t, present)
		require.Equal(t, literal, os.Args[len(os.Args)-1])
		return
	}
	binary, err := os.Executable()
	require.NoError(t, err)
	path := filepath.Join(t.TempDir(), "tool=debug")
	require.NoError(t, os.Symlink(binary, path))
	args := BuildDockerExecArgs(DockerExecArgs{
		Container: lifecycleContainerName,
		UnsetEnv:  []string{"PWD"},
		Command: []string{
			path,
			"-test.run=^TestUnsetBeforeExecutingPathWithEquals$",
			"--",
			literal,
		},
	})
	require.Equal(t, "/bin/sh", args[2])
	cmd := exec.CommandContext(
		t.Context(),
		"/bin/sh",
		args[3:]...) // #nosec G204 -- Re-run this test binary.
	cmd.Env = []string{"DEVSY_UNSET_CHILD=1", "PWD=/"}
	output, err := cmd.CombinedOutput()
	require.NoError(t, err, "%s", output)
	require.Contains(t, string(output), "PASS")
}
