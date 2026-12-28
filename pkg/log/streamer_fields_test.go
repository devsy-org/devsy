package log

import (
	"fmt"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/secretmask"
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
	request, ok := fields["request"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, request["Authorization"], "abc.def")
	assert.Equal(t, "dana", fields["user"])
}

func TestJSONStreamKeepsStructuredFields(t *testing.T) {
	logs := InitTestObserved(t, zapcore.DebugLevel)
	ReadJSONStream(strings.NewReader(`{"level":"info","msg":"started","workspace":"api"}` + "\n"))

	require.Equal(t, 1, logs.Len())
	assert.Equal(t, "api", logs.All()[0].ContextMap()["workspace"])
}

func TestStreamerMasksConfiguredSecretsThatJSONEscapes(t *testing.T) {
	const secret = `relay"secret\123`
	line := `{"level":"info","msg":"m","detail":"relay\"secret\\123",` +
		`"nested":[{"value":"relay\"secret\\123"}]}`
	options := StreamerOptions{Redactor: secretmask.NewRedactor([]string{"PASSWORD=" + secret})}

	for name, feed := range map[string]func(*JSONLogStreamer) error{
		"write": func(s *JSONLogStreamer) error { _, err := s.Write([]byte(line + "\n")); return err },
		"line":  func(s *JSONLogStreamer) error { s.LogLine(line); return nil },
	} {
		t.Run(name, func(t *testing.T) {
			logs := InitTestObserved(t, zapcore.DebugLevel)
			streamer := NewJSONLogStreamer(options)
			require.NoError(t, feed(streamer))
			require.NoError(t, streamer.Close())

			require.Equal(t, 1, logs.Len())
			fields := logs.All()[0].ContextMap()
			assert.Equal(t, "***", fields["detail"])
			assert.NotContains(t, fmt.Sprintf("%v", fields["nested"]), "secret")
		})
	}
}

func TestStreamerKeepsLargeIntegers(t *testing.T) {
	_, fields := relayedRecord(t, `{"level":"info","msg":"m","unsigned":9223372036854775809,`+
		`"huge":123456789012345678901234567890,"ratio":0.5}`)

	assert.Equal(t, uint64(9223372036854775809), fields["unsigned"])
	assert.Equal(t, "123456789012345678901234567890", fmt.Sprint(fields["huge"]))
	assert.InDelta(t, 0.5, fields["ratio"], 0)
}

func TestStreamerMasksCredentialFieldNamedLikeASecret(t *testing.T) {
	const line = `{"level":"info","msg":"m","token":"unregistered-value"}`
	for name, feed := range map[string]func(*JSONLogStreamer) error{
		"write": func(s *JSONLogStreamer) error { _, err := s.Write([]byte(line + "\n")); return err },
		"line":  func(s *JSONLogStreamer) error { s.LogLine(line); return nil },
	} {
		t.Run(name, func(t *testing.T) {
			logs := InitTestObserved(t, zapcore.DebugLevel)
			streamer := NewJSONLogStreamer(StreamerOptions{
				CaptureLines: 1,
				Redactor:     secretmask.NewRedactor([]string{"PASSWORD=token"}),
			})
			require.NoError(t, feed(streamer))
			require.NoError(t, streamer.Close())

			require.Equal(t, 1, logs.Len())
			fields := logs.All()[0].ContextMap()
			assert.NotContains(t, fmt.Sprintf("%v", fields), "unregistered-value")
			assert.NotContains(t, streamer.ErrorOutput(), "unregistered-value")
		})
	}
}

func TestStreamerCaptureMasksEscapedSecrets(t *testing.T) {
	InitTestObserved(t, zapcore.DebugLevel)
	streamer := NewJSONLogStreamer(StreamerOptions{
		CaptureLines: 3,
		Redactor:     secretmask.NewRedactor([]string{`PASSWORD=relay"secret123`}),
	})
	input := `{"level":"error","msg":"m","detail":"relay\"secret123"}` + "\n" +
		`{"level":"error","msg":"m","twice":"relay\"secret123","twice":"public"}` +
		"\nplain line\n"
	_, err := streamer.Write([]byte(input))
	require.NoError(t, err)
	require.NoError(t, streamer.Close())

	assert.NotContains(t, streamer.ErrorOutput(), "secret123")
	assert.Contains(t, streamer.ErrorOutput(), `"twice":"public"`)
	assert.Contains(t, streamer.ErrorOutput(), "plain line")
}

func TestStreamerCaptureDropsRecordsItCannotMask(t *testing.T) {
	InitTestObserved(t, zapcore.DebugLevel)
	streamer := NewJSONLogStreamer(StreamerOptions{
		CaptureLines: 1,
		Redactor:     secretmask.NewRedactor([]string{`A=":"`, `B=relay"secret123`}),
	})
	_, err := streamer.Write([]byte(
		`{"level":"error","msg":"m","twice":"relay\"secret123","twice":"public"}` + "\n",
	))
	require.NoError(t, err)
	require.NoError(t, streamer.Close())

	assert.Equal(t, "***", streamer.ErrorOutput())
}
