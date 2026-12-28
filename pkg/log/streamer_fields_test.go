package log

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap/zapcore"
)

func relayedRecord(t *testing.T, line string) (message string, fields map[string]any) {
	t.Helper()
	logs := InitTestObserved(t, zapcore.DebugLevel)
	streamer := NewJSONLogStreamer(StreamerOptions{})
	streamer.LogLine(line)
	require.NoError(t, streamer.Close())
	require.Equal(t, 1, logs.Len())
	entry := logs.All()[0]
	return entry.Message, entry.ContextMap()
}

func TestStreamerKeepsStructuredFields(t *testing.T) {
	message, fields := relayedRecord(t, `{"level":"warn","ts":"2026-01-02T03:04:05Z",`+
		`"msg":"pull failed","image":"ubuntu","attempt":3,"error":"timeout"}`)

	assert.Equal(t, "pull failed: timeout", message)
	assert.Equal(t, "ubuntu", fields["image"])
	assert.Equal(t, int64(3), fields["attempt"])
	assert.NotContains(t, fields, "error")
	assert.NotContains(t, fields, "ts")
}

func TestStreamerKeepsNonTextErrors(t *testing.T) {
	_, fields := relayedRecord(t, `{"level":"error","msg":"failed","error":{"code":"E1"}}`)

	assert.Equal(t, map[string]any{"code": "E1"}, fields["error"])
}

func TestStreamerMasksCredentialFields(t *testing.T) {
	_, fields := relayedRecord(t, `{"level":"info","msg":"login","token":"hunter2hunter2",`+
		`"request":{"Authorization":"Bearer abc.def"},"user":"dana"}`)

	assert.NotContains(t, fields["token"], "hunter2")
	assert.NotContains(t, fields["request"], "abc.def")
	assert.Equal(t, "dana", fields["user"])
}

func TestJSONStreamKeepsStructuredFields(t *testing.T) {
	logs := InitTestObserved(t, zapcore.DebugLevel)
	ReadJSONStream(strings.NewReader(`{"level":"info","msg":"started","workspace":"api"}` + "\n"))

	require.Equal(t, 1, logs.Len())
	assert.Equal(t, "api", logs.All()[0].ContextMap()["workspace"])
}
