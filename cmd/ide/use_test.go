package ide_test

import (
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/devsy-org/devsy/cmd/flags"
	"github.com/devsy-org/devsy/cmd/ide"
	"github.com/devsy-org/devsy/internal/ide/openvscode"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestIDEUseMergesOptionsAndSelectsDefault(t *testing.T) {
	isolateIDEConfig(t)
	require.NoError(t, runIDE(t, "set", "openvscode",
		"-o", "FORWARD_PORTS=false", "-o", "BIND_ADDRESS=127.0.0.1:2000"))
	t.Setenv("DEVSY_IDE_OPENVSCODE_VERSION", "v1.90.0")
	t.Setenv("DEVSY_IDE_OPENVSCODE_BIND_ADDRESS", "127.0.0.1:3000")

	require.NoError(t, runIDE(t, "use", "OPENVSCODE", "--option", "VERSION=v1.95.0"))

	cfg, err := config.LoadConfig("", "")
	require.NoError(t, err)
	require.Equal(t, "openvscode", cfg.Current().DefaultIDE)
	require.Equal(t, map[string]config.OptionValue{
		"FORWARD_PORTS": {Value: "false", UserProvided: true},
		"BIND_ADDRESS":  {Value: "127.0.0.1:3000", UserProvided: true},
		"VERSION":       {Value: "v1.95.0", UserProvided: true},
	}, cfg.IDEOptions("openvscode"))
}

func TestIDESetRejectsInvalidOptionsWithoutChangingConfig(t *testing.T) {
	isolateIDEConfig(t)
	require.NoError(t, runIDE(t, "use", "vscode"))
	require.NoError(t, runIDE(t, "set", "OPENVSCODE", "-o", "FORWARD_PORTS=false"))

	err := runIDE(t, "set", "openvscode", "-o", "VERSION=v1.95.0", "-o", "FORWARD_PORTS=invalid")
	require.ErrorContains(t, err, "FORWARD_PORTS")

	cfg, err := config.LoadConfig("", "")
	require.NoError(t, err)
	require.Equal(t, "vscode", cfg.Current().DefaultIDE)
	require.Equal(t, map[string]config.OptionValue{
		"FORWARD_PORTS": {Value: "false", UserProvided: true},
	}, cfg.IDEOptions("openvscode"))
}

func isolateIDEConfig(t *testing.T) {
	t.Helper()
	config.ResetPathManager()
	t.Cleanup(config.ResetPathManager)
	home := t.TempDir()
	t.Setenv(config.EnvHome, home)
	t.Setenv(config.EnvConfig, filepath.Join(home, "config.yaml"))
	for name := range openvscode.Options {
		key := "DEVSY_IDE_OPENVSCODE_" + name
		t.Setenv(key, "")
		require.NoError(t, os.Unsetenv(key))
	}
}

func runIDE(t *testing.T, args ...string) error {
	t.Helper()
	command := ide.NewIDECmd(&flags.GlobalFlags{})
	command.SetArgs(args)
	command.SetOut(io.Discard)
	command.SetErr(io.Discard)
	return command.ExecuteContext(t.Context())
}
