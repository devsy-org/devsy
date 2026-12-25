package redact

import (
	"bytes"
	"log/slog"
	"strings"
	"testing"
)

const (
	keyNote   = "note"
	keyDetail = "detail"
	keyAuth   = "auth"
	keyPath   = "path"
	keyArg    = "arg"
	keyUser   = "user"
	itemsPath = "/v1/items"
)

type secretValuer struct{ value, credential string }

func (v secretValuer) LogValue() slog.Value {
	return slog.GroupValue(
		slog.String(keyNote, "id "+v.value),
		slog.String(keyPassword, v.credential),
	)
}

func TestHandlerRedactsRegisteredAndCredentialAttrs(t *testing.T) {
	t.Parallel()
	registered := slogCanary(t, "{{canary:attr-registered}}")
	credential := slogCanary(t, "{{canary:attr-credential}}")
	r := New(Options{Values: []string{registered}})
	var out bytes.Buffer
	h := NewHandler(slog.NewJSONHandler(&out, nil), r)
	err := handleSlogTestRecord(h, "request complete "+registered,
		slog.String(keyPassword, credential),
		slog.Any(keyDetail, secretValuer{registered, credential}),
		slog.Group(keyAuth, slog.String(keyUser, credential)),
		slog.String(keyPath, itemsPath),
	)
	if err != nil {
		t.Fatal(err)
	}
	checkSlogOutput(
		t,
		out.String(),
		[]string{registered, credential},
		[]string{itemsPath, "id ***"},
	)
}

func TestHandlerCatchesUnicodeEscapedSecret(t *testing.T) {
	t.Parallel()
	canary := slogCanary(t, "{{canary:attr-escape}}")
	r := New(Options{Values: []string{"<" + canary + ">"}})
	var out bytes.Buffer
	logger := slog.New(NewHandler(slog.NewJSONHandler(&out, nil), r))
	logger.Info("done", slog.String(keyArg, "<"+canary+">"))
	checkSlogOutput(t, out.String(), []string{canary, `\u003c`}, []string{"done", defaultMask})
}

func TestHandlerNilRedactorMasksCredentialAttrs(t *testing.T) {
	t.Parallel()
	credential := slogCanary(t, "{{canary:attr-nil}}")
	if got := handleAttr(t, nil, slog.String(keyPath, "/v1")); got.Value.String() != "/v1" {
		t.Errorf("public attribute changed: %v", got)
	}
	if got := handleAttr(
		t,
		nil,
		slog.String(keyPassword, credential),
	); got.Value.String() != defaultMask {
		t.Errorf("credential attribute not masked: %v", got)
	}
}

func TestReviewSensitiveAttrKeyWithRegisteredSubstring(t *testing.T) {
	t.Parallel()
	registered := slogCanary(t, "{{canary:attr-key}}")
	credential := slogCanary(t, "{{canary:attr-value}}")
	r := New(Options{Values: []string{registered}})
	var out bytes.Buffer
	logger := slog.New(NewHandler(slog.NewJSONHandler(&out, nil), r))
	attr := slog.String(keyPassword, credential)
	attr.Key = "PassWord-" + registered
	logger.Info("request complete", attr, slog.String(keyPath, itemsPath))
	checkSlogOutput(
		t,
		out.String(),
		[]string{registered, credential},
		[]string{`"***":"***"`, itemsPath},
	)
}

func slogCanary(t *testing.T, placeholder string) string {
	t.Helper()
	value, err := expandPlaceholders(placeholder)
	if err != nil {
		t.Fatal(err)
	}
	return value
}

func checkSlogOutput(t *testing.T, output string, absent, present []string) {
	t.Helper()
	for _, value := range absent {
		if strings.Contains(output, value) {
			t.Errorf("output contains %q: %s", value, output)
		}
	}
	for _, value := range present {
		if !strings.Contains(output, value) {
			t.Errorf("output lacks %q: %s", value, output)
		}
	}
}
