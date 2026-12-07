package cmd

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/devsy-org/devsy/pkg/exitcode"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const platformCommand = "platform"

// An invalid --log-level on a platform command must reach the root as an
// error so it renders as the structured CLI error, not a direct process exit.
func TestPlatformProviderInvalidLogLevelRendersJSONError(t *testing.T) {
	t.Setenv(config.EnvPlatformEnabled, config.BoolTrue)
	t.Setenv(config.EnvUI, "")

	rootCmd, _ := BuildRoot()
	rootCmd.SetOut(&bytes.Buffer{})
	rootCmd.SetErr(&bytes.Buffer{})
	rootCmd.SetArgs([]string{
		platformCommand, "provider", "health", "--log-level=loud", "--log-format=json",
	})
	execErr := rootCmd.Execute()
	require.ErrorContains(t, execErr, `invalid log level "loud"`)

	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	original := os.Stderr
	os.Stderr = writer
	code := exitCodeForError(execErr, true)
	os.Stderr = original
	require.NoError(t, writer.Close())
	data, err := io.ReadAll(reader)
	require.NoError(t, err)
	require.NoError(t, reader.Close())

	assert.Equal(t, exitcode.Failure, code)
	var envelope map[string]any
	require.NoError(t, json.Unmarshal(bytes.TrimSpace(data), &envelope), "stderr: %q", data)
	assert.Contains(t, envelope["message"], `invalid log level "loud"`)
}
