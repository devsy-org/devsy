package redact

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

const (
	invKey   = "k"
	invInner = "a"
	invGroup = "g"
)

const invalidSecret = "\xff\xfeBinSecretValue\x80\x81tail"

// A registered value may hold bytes that are not UTF-8. The handler must
// match it before the text is made valid, or the lossy copy that reaches the
// sink no longer equals the registered value.
func TestHandlerMasksRegisteredValuesThatAreNotUTF8(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{invalidSecret}})
	attrs := map[string]slog.Attr{
		"invalid string":    slog.String(invKey, invalidSecret),
		"invalid prefixed":  slog.String(invKey, "before "+invalidSecret+" after"),
		"invalid bytes":     slog.Any(invKey, []byte(invalidSecret)),
		"invalid any map":   slog.Any(invKey, map[string]any{"a": invalidSecret}),
		"invalid any slice": slog.Any(invKey, []any{invalidSecret, 1}),
		"invalid any bytes": slog.Any(invKey, map[string]any{"a": []byte(invalidSecret)}),
		"invalid nested": slog.Any(
			invKey,
			map[string]any{"a": []any{map[string]any{"b": invalidSecret}}},
		),
		"invalid key":          slog.String(invalidSecret, "v"),
		"invalid group":        slog.Group(invalidSecret, slog.String(invInner, "b")),
		"invalid group value":  slog.Group(invGroup, slog.String(invInner, invalidSecret)),
		"invalid string slice": slog.Any(invKey, []string{invalidSecret}),
		"invalid map key":      slog.Any(invKey, map[string]string{invalidSecret: "v"}),
	}
	for name, attr := range attrs {
		var out bytes.Buffer
		logger := slog.New(NewHandler(slog.NewJSONHandler(&out, nil), r))
		logger.Info("m", attr)
		if strings.Contains(out.String(), "BinSecretValue") {
			t.Errorf("%s leaked: %s", name, out.String())
		}
	}
	var out bytes.Buffer
	slog.New(NewHandler(slog.NewJSONHandler(&out, nil), r)).WithGroup(invalidSecret).Info("m")
	if strings.Contains(out.String(), "BinSecretValue") {
		t.Errorf("WithGroup leaked: %s", out.String())
	}
	out.Reset()
	slog.New(NewHandler(slog.NewJSONHandler(&out, nil), r)).Info("saw " + invalidSecret)
	if strings.Contains(out.String(), "BinSecretValue") {
		t.Errorf("message leaked: %s", out.String())
	}
}

// A value registered in its lossy form still matches text that holds the raw
// bytes.
func TestHandlerMasksTheLossyFormOfInvalidBytes(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"\uFFFDLossySecretValue\uFFFD"}})
	var out bytes.Buffer
	slog.New(NewHandler(slog.NewJSONHandler(&out, nil), r)).
		Info("m", slog.String(invKey, "\xffLossySecretValue\xfe"))
	if strings.Contains(out.String(), "LossySecretValue") {
		t.Errorf("leaked: %s", out.String())
	}
}
