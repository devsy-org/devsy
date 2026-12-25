package feature

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInstallWrapperSaysWhenBashIsMissing(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the wrapper runs inside Linux containers")
	}

	dir := t.TempDir()
	featureDir := filepath.Join(dir, "0")
	bin := filepath.Join(dir, "bin")
	require.NoError(t, os.MkdirAll(featureDir, 0o750))
	require.NoError(t, os.MkdirAll(bin, 0o750))
	for _, tool := range []string{"chmod", "head", "grep"} {
		path, err := exec.LookPath(tool)
		require.NoError(t, err)
		require.NoError(t, os.Symlink(path, filepath.Join(bin, tool)))
	}

	files := map[string]string{
		filepath.Join(dir, "devcontainer-features.builtin.env"): "",
		filepath.Join(featureDir, "devcontainer-features.env"):  "",
		filepath.Join(featureDir, "install.sh"):                 "#!/usr/bin/env bash\n",
		filepath.Join(featureDir, "devcontainer-features-install.sh"): GetFeatureInstallWrapperScript(
			"node",
			&config.FeatureConfig{Name: "Node"},
			nil,
		),
	}
	for path, content := range files {
		require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	}

	cmd := exec.Command("/bin/sh", "./devcontainer-features-install.sh")
	cmd.Dir = featureDir
	cmd.Env = []string{"PATH=" + bin}
	out, err := cmd.CombinedOutput()

	require.Error(t, err)
	assert.Contains(t, string(out), "This Feature needs bash")
}
