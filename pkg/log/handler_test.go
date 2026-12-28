package log

import (
	"bytes"
	"errors"
	"log/slog"
	"net/url"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

func render(t *testing.T, format string, write func(*slog.Logger)) string {
	t.Helper()
	var out bytes.Buffer
	levelVar.Set(slog.LevelDebug)
	write(slog.New(newHandler(format, &out)))
	return out.String()
}

func TestDurationsAreSecondsInJSONAndReadableInText(t *testing.T) {
	write := func(l *slog.Logger) { l.Info("m", "took", 1500*time.Millisecond) }

	assert.Contains(t, render(t, formatJSON, write), `"took":1.5`)
	assert.Contains(t, render(t, formatText, write), `"took":"1.5s"`)
}

func TestNilStringerDoesNotPanic(t *testing.T) {
	for _, format := range []string{formatJSON, formatText, "logfmt"} {
		out := render(t, format, func(l *slog.Logger) { l.Info("m", "url", (*url.URL)(nil)) })

		assert.Contains(t, out, "<nil>", format)
	}
}

func TestConsoleKeepsBoundValuesAndEnvelopeNamedFields(t *testing.T) {
	out := render(t, formatText, func(l *slog.Logger) {
		bound := bytes.NewBufferString("A")
		derived := l.With("buffer", bound, "msg", "bound-msg")
		bound.WriteString("B")
		derived.Info("m", "time", "user-time", "level", "user-level")
	})

	assert.Contains(
		t,
		out,
		`{"buffer":"A","msg":"bound-msg","time":"user-time","level":"user-level"}`,
	)
}

func TestConsoleSnapshotsBoundMapsAndSlices(t *testing.T) {
	out := render(t, formatText, func(l *slog.Logger) {
		values := map[string]string{"a": "<before>"}
		list := []int{1}
		derived := l.With("map", values, "list", list, "err", errors.New("boom"))
		values["a"], list[0] = "after", 2
		derived.Info("m")
	})

	assert.Contains(t, out, `{"map":{"a":"<before>"},"list":[1],"err":"boom"}`)
}

type publicOnly struct{ Private string }

func (publicOnly) MarshalLog() any { return "public" }

func TestLogrSinkKeepsNamesMarshalersAndSuppliedError(t *testing.T) {
	logs := InitTestObserved(t, zapcore.DebugLevel)
	logger := logr.New(LogrSink()).WithName("outer").WithName("inner")

	logger.Error(errors.New("actual"), "m", "error", "extra", "value", publicOnly{"private"})

	require.Len(t, logs.All(), 1)
	assert.Equal(t, map[string]any{
		"logger": "outer.inner", "error": "actual", "value": "public",
	}, logs.All()[0].ContextMap())
}

type lazy struct{}

func (lazy) LogValue() slog.Value { return slog.StringValue("resolved") }

func TestObserverResolvesValuesAndQualifiesGroups(t *testing.T) {
	logs := InitTestObserved(t, zapcore.DebugLevel)

	current.Load().With("key", "root").WithGroup("scope").Info("m", "key", lazy{})

	require.Len(t, logs.All(), 1)
	assert.Equal(t, map[string]any{
		"key": "root", "scope": map[string]any{"key": "resolved"},
	}, logs.All()[0].ContextMap())
}

func TestUnderlyingZapLoggerWritesThroughThePackageLogger(t *testing.T) {
	trace, ok := LevelFromString(LevelTraceName)
	require.True(t, ok)
	logs := InitTestObserved(t, trace)

	Underlying().Named("aws").With(zap.String("region", "eu")).Log(trace, "m", zap.Int("n", 2))

	require.Len(t, logs.All(), 1)
	assert.Equal(t, trace, logs.All()[0].Level)
	assert.Equal(t, map[string]any{
		"logger": "aws", "region": "eu", "n": int64(2),
	}, logs.All()[0].ContextMap())
}
