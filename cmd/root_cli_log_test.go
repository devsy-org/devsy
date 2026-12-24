package cmd

import (
	"os"
	"testing"

	"github.com/devsy-org/devsy/internal/supportbundle"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAFailedCommandReachesTheLogAndTheSupportBundle(t *testing.T) {
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	t.Setenv(config.EnvDisableTelemetry, config.BoolTrue)
	original := os.Args
	t.Cleanup(func() { os.Args = original })
	os.Args = []string{devsy, "context", "delete", "no-such-context"}

	require.NotZero(t, run())

	files, err := supportbundle.Collect(supportbundle.Options{DataDir: home, About: "test"})
	require.NoError(t, err)

	contents := map[string]string{}
	for _, file := range files {
		contents[file.Name] = string(file.Data)
	}
	assert.Contains(t, contents["cli/cli.log"], `"command":"devsy context delete"`)
}
