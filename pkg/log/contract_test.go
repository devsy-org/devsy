package log

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func restoreLogger(t *testing.T) {
	t.Helper()
	prev := current.Load()
	t.Cleanup(func() { current.Store(prev) })
}

func TestInitFallsBackToEnvironment(t *testing.T) {
	restoreLogger(t)
	t.Setenv(config.EnvLogLevel, LevelDebugName)
	Init(Config{})
	assert.True(t, DebugEnabled())

	Init(Config{Level: LevelErrorName})
	assert.False(t, InfoEnabled(), "the flag value beats DEVSY_LOG_LEVEL")
}

func TestInitFormatFromEnvironmentAndAliases(t *testing.T) {
	restoreLogger(t)
	for _, tc := range []struct {
		name   string
		env    string
		format string
		isJSON bool
	}{
		{"env json", formatJSON, "", true},
		{"flag beats env", formatJSON, formatText, false},
		{"plain is text", "", "plain", false},
		{formatText, "", formatText, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv(config.EnvLogFormat, tc.env)
			Init(Config{Level: LevelInfoName, Format: tc.format})
			var sink strings.Builder
			remove := AddSink(&sink)
			defer remove()
			Info("contract line")
			_ = Sync()
			var record map[string]any
			err := json.Unmarshal([]byte(strings.TrimSpace(sink.String())), &record)
			assert.Equal(t, tc.isJSON, err == nil, "output: %q", sink.String())
		})
	}
}

func pipeStderr(t *testing.T) {
	t.Helper()
	reader, writer, err := os.Pipe()
	require.NoError(t, err)
	original := os.Stderr
	os.Stderr = writer
	t.Cleanup(func() {
		os.Stderr = original
		_ = writer.Close()
		_ = reader.Close()
	})
}

func TestResolveFormat(t *testing.T) {
	pipeStderr(t)
	assert.Equal(t, "text", resolveFormat("plain"))
	assert.Equal(t, "json", resolveFormat("json"))
	assert.Equal(t, "logfmt", resolveFormat("logfmt"))
	assert.Equal(t, "json", resolveFormat(FormatAuto))
	assert.Equal(t, "json", resolveFormat(""))
}

func TestLevelHelpersAndForwardFlags(t *testing.T) {
	restoreLogger(t)
	for _, tc := range []struct {
		level   string
		info    bool
		debug   bool
		trace   bool
		forward []string
	}{
		{LevelErrorName, false, false, false, []string{LogLevelFlag, "error"}},
		{LevelWarnName, false, false, false, []string{LogLevelFlag, "warn"}},
		{LevelInfoName, true, false, false, []string{LogLevelFlag, "info"}},
		{LevelDebugName, true, true, false, []string{LogLevelFlag, "debug"}},
		{LevelTraceName, true, true, true, []string{LogLevelFlag, "trace"}},
	} {
		t.Run(tc.level, func(t *testing.T) {
			Init(Config{Level: tc.level})
			assert.Equal(t, tc.info, InfoEnabled())
			assert.Equal(t, tc.debug, DebugEnabled())
			assert.Equal(t, tc.trace, TraceEnabled())
			assert.Equal(t, tc.forward, ForwardFlagArgs())
			assert.Equal(t, " "+strings.Join(tc.forward, " "), ForwardFlagString())
		})
	}
}

func TestInitProviderDefaultsToInfoJSON(t *testing.T) {
	restoreLogger(t)
	t.Setenv(config.EnvLogLevel, "")
	t.Setenv(config.EnvLogFormat, "")
	InitProvider("sample")
	var sink strings.Builder
	remove := AddSink(&sink)
	defer remove()
	Debug("hidden")
	Info("shown")
	_ = Sync()

	lines := strings.Split(strings.TrimSpace(sink.String()), "\n")
	require.Len(t, lines, 1)
	var record map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &record))
	assert.Equal(t, "sample", record["logger"])
	assert.Equal(t, "shown", record["msg"])
}

func TestInitProviderHonorsEnvironment(t *testing.T) {
	restoreLogger(t)
	t.Setenv(config.EnvLogLevel, LevelDebugName)
	t.Setenv(config.EnvLogFormat, "logfmt")
	InitProvider("sample")
	assert.True(t, DebugEnabled())
}
