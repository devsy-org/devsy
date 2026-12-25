package log

import (
	"bytes"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func TestJSONLogStreamerRedactsCapturedLines(t *testing.T) {
	streamer := NewJSONLogStreamer(StreamerOptions{
		FallbackLevel: LevelInfo,
		CaptureLines:  2,
		Redactor:      secretmask.NewRedactor([]string{"TOKEN=DEVSY_STREAM_SECRET_846297"}),
	})
	_, _ = streamer.Write([]byte("token=DEVSY_STREAM_SECRET_846297\n"))
	if err := streamer.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := streamer.ErrorOutput(); strings.Contains(got, "DEVSY_STREAM_SECRET_846297") {
		t.Fatalf("captured output leaked secret: %q", got)
	}
}

func TestJSONLogStreamerCombinesConfiguredAndEnvironmentRedaction(t *testing.T) {
	t.Setenv("DEVSY_STREAM_ENV_SECRET", "stream-env-secret-846299")
	streamer := NewJSONLogStreamer(StreamerOptions{
		FallbackLevel: LevelInfo,
		CaptureLines:  1,
		Redactor:      secretmask.NewRedactor([]string{"TOKEN=stream-config-secret-846300"}),
	})
	_, _ = streamer.Write([]byte("stream-env-secret-846299 stream-config-secret-846300 canary\n"))
	if err := streamer.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if got := streamer.ErrorOutput(); strings.Contains(got, "stream-env-secret-846299") ||
		strings.Contains(got, "stream-config-secret-846300") {
		t.Fatalf("combined redaction leaked secret: %q", got)
	}
	if got := streamer.ErrorOutput(); !strings.Contains(got, "canary") {
		t.Fatalf("expected a non-secret canary in captured output, got %q", got)
	}
}

func streamTestOutput(t *testing.T, input string, options StreamerOptions) []observerEntry {
	t.Helper()
	logs := InitTestObserved(t, zapcore.DebugLevel)
	streamer := NewJSONLogStreamer(options)
	_, err := streamer.Write([]byte(input))
	require.NoError(t, err)
	require.NoError(t, streamer.Close())

	entries := logs.All()
	output := make([]observerEntry, len(entries))
	for i, entry := range entries {
		output[i] = observerEntry{Level: entry.Level, Message: entry.Message}
	}
	return output
}

type observerEntry struct {
	Level   zapcore.Level
	Message string
}

func TestJSONLogStreamerStructuredLogPreservesLevel(t *testing.T) {
	entries := streamTestOutput(
		t,
		`{"level":"debug","ts":"2026-09-01T08:27:30.002Z","msg":"received docker credentials post data: bytes=23"}`+"\n",
		StreamerOptions{FallbackLevel: LevelInfo},
	)
	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.DebugLevel, entries[0].Level)
	assert.Equal(t, "received docker credentials post data: bytes=23", entries[0].Message)
	assert.NotContains(t, entries[0].Message, `{"level":"debug"`)
}

func TestJSONLogStreamerSupportsMessageField(t *testing.T) {
	entries := streamTestOutput(
		t,
		`{"level":"warn","message":"example warning"}`+"\n",
		StreamerOptions{
			FallbackLevel: LevelInfo,
		},
	)

	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.WarnLevel, entries[0].Level)
	assert.Equal(t, "example warning", entries[0].Message)
}

func TestJSONLogStreamerUnknownLevelUsesFallback(t *testing.T) {
	line := `{"msg":"application JSON output"}`
	entries := streamTestOutput(
		t,
		line+"\n",
		StreamerOptions{FallbackLevel: LevelInfo},
	)

	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.InfoLevel, entries[0].Level)
	assert.Equal(t, line, entries[0].Message)
}

func TestJSONLogStreamerPlainTextUsesFallbackLevel(t *testing.T) {
	entries := streamTestOutput(
		t,
		"#12 [4/8] RUN apt-get update\n",
		StreamerOptions{
			FallbackLevel: LevelInfo,
		},
	)
	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.InfoLevel, entries[0].Level)
	assert.Equal(t, "#12 [4/8] RUN apt-get update", entries[0].Message)
}

func TestJSONLogStreamerMalformedJSONUsesFallbackLevel(t *testing.T) {
	line := `{"level":"debug","msg":`
	entries := streamTestOutput(
		t,
		line+"\n",
		StreamerOptions{FallbackLevel: LevelInfo},
	)

	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.InfoLevel, entries[0].Level)
	assert.Equal(t, line, entries[0].Message)
}

func TestJSONLogStreamerMixedStream(t *testing.T) {
	entries := streamTestOutput(
		t,
		strings.Join([]string{
			"#1 loading build definition",
			`{"level":"debug","msg":"received docker credentials post data: bytes=23"}`,
			"#2 building image",
			"",
		}, "\n"),
		StreamerOptions{FallbackLevel: LevelInfo},
	)

	require.Len(t, entries, 3)
	assert.Equal(t, zapcore.InfoLevel, entries[0].Level)
	assert.Equal(t, "#1 loading build definition", entries[0].Message)
	assert.Equal(t, zapcore.DebugLevel, entries[1].Level)
	assert.Equal(t, "received docker credentials post data: bytes=23", entries[1].Message)
	assert.Equal(t, zapcore.InfoLevel, entries[2].Level)
	assert.Equal(t, "#2 building image", entries[2].Message)
}

func TestJSONLogStreamerNoDoubleWrappedStructuredOutput(t *testing.T) {
	entries := streamTestOutput(
		t,
		`{"level":"debug","msg":"credential request received"}`+"\n",
		StreamerOptions{
			FallbackLevel: LevelInfo,
		},
	)

	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.DebugLevel, entries[0].Level)
	assert.NotContains(t, entries[0].Message, `{"level":"debug"`)
}

func TestJSONLogStreamerTabDelimitedLevelPrefix(t *testing.T) {
	entries := streamTestOutput(
		t,
		"2026-09-01T08:27:30.002Z\tDEBUG\tcredential request received\n",
		StreamerOptions{
			FallbackLevel:       LevelInfo,
			DetectLevelPrefixes: true,
		},
	)

	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.DebugLevel, entries[0].Level)
	assert.Equal(
		t,
		"2026-09-01T08:27:30.002Z\tDEBUG\tcredential request received",
		entries[0].Message,
	)
}

func TestJSONLogStreamerCaptureLinesIsBounded(t *testing.T) {
	logs := InitTestObserved(t, zapcore.DebugLevel)
	streamer := NewJSONLogStreamer(StreamerOptions{
		FallbackLevel: LevelInfo,
		CaptureLines:  1,
	})
	_, err := streamer.Write([]byte("first\nsecond\n"))
	require.NoError(t, err)
	require.NoError(t, streamer.Close())

	assert.Equal(t, "second", streamer.ErrorOutput())
	assert.Len(t, logs.All(), 2)
}

func TestJSONLogStreamerCaptureBytesIsBounded(t *testing.T) {
	const maxBytes = 16
	streamer := NewJSONLogStreamer(StreamerOptions{
		CaptureLines: 25,
		CaptureBytes: maxBytes,
	})
	_, err := streamer.Write([]byte("first line\nsecond line\n"))
	require.NoError(t, err)
	require.NoError(t, streamer.Close())

	assert.LessOrEqual(t, len(streamer.ErrorOutput()), maxBytes)
	assert.Equal(t, "second line", streamer.ErrorOutput())
}

func TestJSONLogStreamerCaptureBytesTruncatesOversizedLine(t *testing.T) {
	const maxBytes = 8
	streamer := NewJSONLogStreamer(StreamerOptions{CaptureBytes: maxBytes})
	_, err := streamer.Write([]byte("prefix-0123456789\n"))
	require.NoError(t, err)
	require.NoError(t, streamer.Close())

	assert.Equal(t, "23456789", streamer.ErrorOutput())
}

func TestJSONLogStreamerFormattedOutputHasNoNestedEnvelope(t *testing.T) {
	var output bytes.Buffer
	previous := sugar.Load()
	encoderConfig := zap.NewDevelopmentEncoderConfig()
	encoderConfig.EncodeLevel = zapcore.CapitalLevelEncoder
	core := zapcore.NewCore(
		zapcore.NewConsoleEncoder(encoderConfig),
		zapcore.AddSync(&output),
		zapcore.DebugLevel,
	)
	sugar.Store(zap.New(core).Sugar())
	t.Cleanup(func() { sugar.Store(previous) })

	streamer := NewJSONLogStreamer(StreamerOptions{FallbackLevel: LevelInfo})
	_, err := streamer.Write([]byte(`{"level":"debug","msg":"credential request received"}` + "\n"))
	require.NoError(t, err)
	require.NoError(t, streamer.Close())

	assert.NotContains(t, output.String(), `INFO {"level":"debug"`)
	assert.Contains(t, output.String(), "DEBUG\tcredential request received")
}

func TestJSONLogStreamerUnknownJSONAsDebug(t *testing.T) {
	const unknownLevel = `{"level":"notice","msg":"unknown level"}`
	const missingLevel = `{"msg":"missing level"}`
	tests := []struct {
		name         string
		line         string
		debugUnknown bool
		wantLevel    zapcore.Level
		wantMessage  string
	}{
		{"unknown_level_as_debug", unknownLevel, true, zapcore.DebugLevel, "unknown level"},
		{"unknown_level_as_fallback", unknownLevel, false, zapcore.InfoLevel, unknownLevel},
		{"missing_level_as_debug", missingLevel, true, zapcore.DebugLevel, "missing level"},
		{"missing_level_as_fallback", missingLevel, false, zapcore.InfoLevel, missingLevel},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := streamTestOutput(t, tt.line+"\n", StreamerOptions{
				FallbackLevel:           LevelInfo,
				TreatUnknownJSONAsDebug: tt.debugUnknown,
			})
			require.Len(t, entries, 1)
			assert.Equal(t, tt.wantLevel, entries[0].Level)
			assert.Equal(t, tt.wantMessage, entries[0].Message)
		})
	}
}

func TestJSONLogStreamerJSONWithPrefixDetection(t *testing.T) {
	const unknownLevel = `{"level":"notice","msg":"no prefix"}`
	const rejectedPrefixJSON = `{"msg":"prefix: WARN something","level":"notice"}`
	const emptyMessageJSON = `{"level":"error","msg":""}`
	tests := []struct {
		name        string
		line        string
		wantLevel   zapcore.Level
		wantMessage string
	}{
		{
			name:        "recognized_json_wins_over_matching_prefix",
			line:        `{"msg":"prefix: WARN something","level":"error"}`,
			wantLevel:   zapcore.ErrorLevel,
			wantMessage: "prefix: WARN something",
		},
		{
			name:        "unknown_json_without_matching_prefix_uses_fallback",
			line:        unknownLevel,
			wantLevel:   zapcore.InfoLevel,
			wantMessage: unknownLevel,
		},
		{
			name:        "rejected_json_reaches_prefix_route",
			line:        rejectedPrefixJSON,
			wantLevel:   zapcore.WarnLevel,
			wantMessage: rejectedPrefixJSON,
		},
		{
			name:        "empty_message_json_uses_fallback",
			line:        emptyMessageJSON,
			wantLevel:   zapcore.InfoLevel,
			wantMessage: emptyMessageJSON,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := streamTestOutput(t, tt.line+"\n", StreamerOptions{
				FallbackLevel:       LevelInfo,
				DetectLevelPrefixes: true,
			})
			require.Len(t, entries, 1)
			assert.Equal(t, tt.wantLevel, entries[0].Level)
			assert.Equal(t, tt.wantMessage, entries[0].Message)
		})
	}
}

func TestJSONLogStreamerRecognizedInfoJSONIgnoresErrorFallbackLevel(t *testing.T) {
	entries := streamTestOutput(
		t,
		`{"level":"info","msg":"structured info"}`+"\n",
		StreamerOptions{FallbackLevel: LevelError},
	)

	require.Len(t, entries, 1)
	assert.Equal(t, zapcore.InfoLevel, entries[0].Level)
	assert.Equal(t, "structured info", entries[0].Message)
}

func TestJSONLogStreamerUndecodableLineWithUnknownJSONAsDebug(t *testing.T) {
	tests := []struct {
		name string
		line string
	}{
		{"plain_text", "plain build output"},
		{"malformed_json", `{"level":"debug","msg":`},
		{"json_without_message", `{"level":"debug"}`},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := streamTestOutput(t, tt.line+"\n", StreamerOptions{
				FallbackLevel:           LevelError,
				TreatUnknownJSONAsDebug: true,
			})
			require.Len(t, entries, 1)
			assert.Equal(t, zapcore.ErrorLevel, entries[0].Level)
			assert.Equal(t, tt.line, entries[0].Message)
		})
	}
}

func TestJSONLogStreamerLevelPrefixRouting(t *testing.T) {
	const warnLine = "2026-09-01T08:27:30Z WARN something happened"
	tests := []struct {
		name         string
		line         string
		detectPrefix bool
		wantLevel    zapcore.Level
	}{
		{"warn_prefix_enabled", warnLine, true, zapcore.WarnLevel},
		{"warn_prefix_disabled", warnLine, false, zapcore.InfoLevel},
		{
			"error_prefix_enabled",
			"2026-09-01T08:27:30Z ERROR something failed",
			true,
			zapcore.ErrorLevel,
		},
		{"unrecognized_level", "2026-09-01T08:27:30Z NOTICE something", true, zapcore.InfoLevel},
		{"untimestamped_warn", "WARN something", true, zapcore.InfoLevel},
		{"first_field_without_colon", "build WARN something", true, zapcore.InfoLevel},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := streamTestOutput(t, tt.line+"\n", StreamerOptions{
				FallbackLevel:       LevelInfo,
				DetectLevelPrefixes: tt.detectPrefix,
			})
			require.Len(t, entries, 1)
			assert.Equal(t, tt.wantLevel, entries[0].Level)
			assert.Equal(t, tt.line, entries[0].Message)
		})
	}
}

func logLineTestOutput(t *testing.T, line string) []observerEntry {
	t.Helper()
	logs := InitTestObserved(t, zapcore.DebugLevel)
	streamer := NewJSONLogStreamer(StreamerOptions{FallbackLevel: LevelInfo})
	streamer.LogLine(line)
	require.NoError(t, streamer.Close())

	entries := logs.All()
	output := make([]observerEntry, len(entries))
	for i, entry := range entries {
		output[i] = observerEntry{Level: entry.Level, Message: entry.Message}
	}
	return output
}

func TestJSONLogStreamerLogLineSkipsBlankInput(t *testing.T) {
	tests := []struct {
		name string
		line string
	}{
		{"empty", ""},
		{"spaces", "   "},
		{"carriage_return", "\r"},
		{"mixed_whitespace", " \r\n\t"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Len(t, logLineTestOutput(t, tt.line), 0)
		})
	}
}

func TestJSONLogStreamerLogLineNormalizesInput(t *testing.T) {
	tests := []struct {
		name        string
		line        string
		wantLevel   zapcore.Level
		wantMessage string
	}{
		{"removes_carriage_returns", "hello\rworld\r", zapcore.InfoLevel, "helloworld"},
		{"trims_spaces", "  padded  ", zapcore.InfoLevel, "padded"},
		{
			"decodes_json_after_cleanup",
			" \r{\"level\":\"warn\",\"msg\":\"padded\r JSON\"}\r ",
			zapcore.WarnLevel,
			"padded JSON",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			entries := logLineTestOutput(t, tt.line)
			require.Len(t, entries, 1)
			assert.Equal(t, tt.wantLevel, entries[0].Level)
			assert.Equal(t, tt.wantMessage, entries[0].Message)
		})
	}
}
