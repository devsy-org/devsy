package redact

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/slogtest"
	"time"
)

type slogHandlerFactory func(io.Writer, *slog.HandlerOptions) slog.Handler

const (
	keyRequest = "request"
	jsonFormat = "json"
)

func slogHandlerFactories() map[string]slogHandlerFactory {
	return map[string]slogHandlerFactory{
		jsonFormat: func(w io.Writer, opts *slog.HandlerOptions) slog.Handler {
			return slog.NewJSONHandler(w, opts)
		},
		"text": func(w io.Writer, opts *slog.HandlerOptions) slog.Handler {
			return slog.NewTextHandler(w, opts)
		},
	}
}

func TestReviewSlogGroupName(t *testing.T) {
	t.Parallel()
	registered := slogCanary(t, "{{canary:slog-group}}")
	r := New(Options{Values: []string{registered}})
	for name, factory := range slogHandlerFactories() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var groupOut, withOut bytes.Buffer
			group := slog.New(NewHandler(factory(&groupOut, nil), r))
			attr := slog.Group(keyRequest, slog.String(keyPath, "/v1/group"))
			attr.Key += "-" + registered
			group.Info("request complete", attr)
			checkSlogOutput(
				t,
				groupOut.String(),
				[]string{registered},
				[]string{"request-***", "/v1/group"},
			)

			with := slog.New(NewHandler(factory(&withOut, nil), r))
			with.WithGroup(attr.Key).
				Info("request complete", slog.String(keyPath, "/v1/with"))
			checkSlogOutput(
				t,
				withOut.String(),
				[]string{registered},
				[]string{"request-***", "/v1/with"},
			)
		})
	}
}

func TestHandlerMasksCredentialsUnderOriginalGroupName(t *testing.T) {
	t.Parallel()
	registered := slogCanary(t, "{{canary:slog-credential-group}}")
	credential := slogCanary(t, "{{canary:slog-group-field}}")
	r := New(Options{Values: []string{registered}})
	var out bytes.Buffer
	logger := slog.New(NewHandler(slog.NewJSONHandler(&out, nil), r))
	group := slog.Group(keyPassword, slog.String(keyUser, credential))
	group.Key += "-" + registered
	logger.WithGroup(group.Key).With(slog.String(keyUser, credential)).Info("with group")
	logger.Info("inline group", group)
	checkSlogOutput(
		t,
		out.String(),
		[]string{registered, credential},
		[]string{"with group", "inline group"},
	)
}

func TestHandlerNilRedactorMasksCredentials(t *testing.T) {
	t.Parallel()
	credential := slogCanary(t, "{{canary:slog-nil}}")
	var out bytes.Buffer
	handler := NewHandler(slog.NewJSONHandler(&out, nil), nil)
	err := handleSlogTestRecord(handler, "Authorization: Bearer "+credential,
		slog.String(keyPassword, credential),
		slog.Any(keyDetail, map[string]string{keyPassword: credential, keyPath: itemsPath}),
	)
	if err != nil {
		t.Fatal(err)
	}
	checkSlogOutput(
		t,
		out.String(),
		[]string{credential},
		[]string{"Authorization:", itemsPath},
	)
}

func TestHandlerConcurrent(t *testing.T) {
	t.Parallel()
	registered := slogCanary(t, "{{canary:slog-concurrent}}")
	r := New(Options{Values: []string{registered}})
	var out bytes.Buffer
	logger := slog.New(NewHandler(slog.NewJSONHandler(&out, nil), r)).
		With(slog.String(keyPath, "/v1/concurrent"))
	const workers = 20
	var wg sync.WaitGroup
	for range workers {
		wg.Go(func() {
			child := logger.WithGroup("worker-" + registered).With(slog.String(keyUser, registered))
			if err := handleSlogTestRecord(child.Handler(), "work "+registered,
				slog.Any(keyDetail, map[string]string{keyNote: registered}),
			); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	checkSlogOutput(t, out.String(), []string{registered}, []string{"/v1/concurrent", "work ***"})
	if got := strings.Count(out.String(), "\n"); got != workers {
		t.Errorf("got %d records, want %d", got, workers)
	}
}

func handleSlogTestRecord(h slog.Handler, message string, attrs ...slog.Attr) error {
	record := slog.NewRecord(time.Time{}, slog.LevelInfo, message, 0)
	record.AddAttrs(attrs...)
	return h.Handle(context.Background(), record)
}

func TestHandlerSlogtest(t *testing.T) {
	t.Parallel()
	for name, factory := range slogHandlerFactories() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			var out bytes.Buffer
			// Go 1.23's TextHandler emits a source even when the PC is zero.
			h := NewHandler(factory(&out, &slog.HandlerOptions{AddSource: name == jsonFormat}), nil)
			if err := slogtest.TestHandler(h, func() []map[string]any {
				return readSlogtestRecords(t, name, out.String())
			}); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func readSlogtestRecords(t *testing.T, format, output string) []map[string]any {
	t.Helper()
	var records []map[string]any
	for line := range strings.SplitSeq(strings.TrimSuffix(output, "\n"), "\n") {
		record := make(map[string]any)
		if format == jsonFormat {
			if err := json.Unmarshal([]byte(line), &record); err != nil {
				t.Fatal(err)
			}
		} else {
			readSlogtestText(t, line, record)
		}
		records = append(records, record)
	}
	return records
}

func readSlogtestText(t *testing.T, line string, record map[string]any) {
	t.Helper()
	// The slogtest cases use only unquoted keys and single-word values.
	for field := range strings.FieldsSeq(line) {
		key, value, ok := strings.Cut(field, "=")
		if !ok {
			t.Fatalf("invalid text field %q in %q", field, line)
		}
		setSlogtestTextField(t, record, key, value)
	}
}

func setSlogtestTextField(t *testing.T, record map[string]any, key, value string) {
	t.Helper()
	group, rest, grouped := strings.Cut(key, ".")
	if !grouped {
		record[key] = value
		return
	}
	if _, exists := record[group]; !exists {
		record[group] = make(map[string]any)
	}
	child, ok := record[group].(map[string]any)
	if !ok {
		t.Fatalf("invalid text group %q in %q", group, key)
	}
	setSlogtestTextField(t, child, rest, value)
}
