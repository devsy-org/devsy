package redact

import (
	"errors"
	"strings"
	"testing"
)

func TestNewStreamRefusesRegisteredValues(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]*Redactor{
		"value":       New(Options{Values: []string{keyPassword}}),
		"environment": New(Options{Environment: []string{"API_TOKEN=privateCanaryX91"}}),
	} {
		stream, err := newCheckedStream(r)
		if !errors.Is(err, errStreamValues) || stream != nil {
			t.Fatalf("%s: got %v, %v; want errStreamValues and no stream", name, stream, err)
		}
	}
}

func TestNewStreamTakesTheBuiltInRules(t *testing.T) {
	t.Parallel()
	for name, r := range map[string]*Redactor{
		"nil":     nil,
		"default": New(Options{}),
		"mask":    New(Options{Mask: "[hidden]"}),
	} {
		stream, err := newCheckedStream(r)
		if err != nil || stream == nil {
			t.Fatalf("%s: got %v, %v", name, stream, err)
		}
		got := stream.RedactChunk("{\"password\":\"privateCanaryX91\"}\n") + stream.Flush()
		if want := "{\"password\":\"***\"}\n"; got != want {
			t.Fatalf("%s: got %q, want %q", name, got, want)
		}
	}
}

func TestStreamMasksAValueThatTheRecordRulesWouldHideTheKeyOf(t *testing.T) {
	t.Parallel()
	const canary = "reviewCanary913"
	inputs := []string{
		"{\n  \"password\": {\n    \"note\": \"" + canary + "\"\n  }\n}\n",
		"{\n  \"password\": [\n    \"" + canary + "\"\n  ]\n}\n",
		"{\n  \"dvsy_example_password\":\n  \"" + canary + "\"\n}\n",
		"{\"pad\": \"" + strings.Repeat("a", streamLineLimit) +
			"\", \"password\":\n\"" + canary + "\"}\n",
	}
	for _, input := range inputs {
		step := 1
		if len(input) > 1000 {
			step = 997
		}
		for cut := 0; cut <= len(input); cut += step {
			assertNoCanary(t, input, cut, canary)
		}
	}
}

func assertNoCanary(t *testing.T, input string, cut int, canary string) {
	t.Helper()
	first := mustStream(t)
	got := first.RedactChunk(input[:cut]) + first.RedactChunk(input[cut:]) + first.Flush()
	second := mustStream(t)
	again := second.RedactChunk(got) + second.Flush()
	if strings.Contains(got, canary) || strings.Contains(again, canary) {
		t.Fatalf("cut %d leaked: %q", cut, got)
	}
}

func mustStream(t *testing.T) *chunkStream {
	t.Helper()
	stream, err := newCheckedStream(nil)
	if err != nil {
		t.Fatal(err)
	}
	return stream
}
