package redact

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

const (
	slogSiblingKey       = "sibling"
	slogSiblingValue     = "preserved"
	slogEncodedOverflow  = `"[truncated 65537 bytes]"`
	slogUnsafeConfigMask = "slog-configured-mask"
)

func TestSlogTextMatchesPublicRedact(t *testing.T) {
	t.Parallel()
	r := valueRedactor()
	for _, input := range []string{
		"plain message",
		"before " + valueFixture + " after",
		"Authorization: Bearer " + valueFixture,
		`{"password":"` + valueFixture + `","note":"ok"}`,
	} {
		got := slogParityJSON(t, r, input, slog.String(keyDetail, input))
		want := r.Redact(input)
		if got["msg"] != want || got[keyDetail] != want {
			t.Errorf("message and attribute do not match Redact: %v", got)
		}
	}
}

func TestSlogStringOutputCutoffs(t *testing.T) {
	t.Parallel()
	r := valueRedactor()
	for _, size := range []int{maxValueBytes - 1, maxValueBytes, maxValueBytes + 1} {
		value := strings.Repeat("<", (size-2)/6) + strings.Repeat("x", (size-2)%6)
		attr := slog.String(keyDetail, value)
		captured := slogParityAttr(t, r, attr)
		if size > maxValueBytes {
			want := valueOverflow(fmt.Sprintf("[truncated %d bytes]", len(value)))
			if captured.Value.Any() != want {
				t.Errorf(
					"encoded size %d: got kind %v, want typed overflow",
					size,
					captured.Value.Kind(),
				)
			}
			continue
		}
		encoded, err := json.Marshal(captured.Value.Any())
		if err != nil || captured.Value.String() != value || len(encoded) != size {
			t.Errorf("encoded size %d: got %d encoded bytes, error %v", size, len(encoded), err)
		}
	}
}

func TestSlogGuardsOverflowReplacement(t *testing.T) {
	t.Parallel()
	r := New(Options{
		Mask:   `\u003cfixture\u003e`,
		Values: []string{"<fixture>", slogEncodedOverflow},
	})
	attr := slog.String(keyDetail, strings.Repeat("q", maxValueBytes+1))
	if got := slogParityAttr(t, r, attr).Value.Any(); got != valueOverflow(defaultMask) {
		t.Errorf("guarded overflow must retain its type and use a safe mask, got %T", got)
	}
	got := slogParityJSON(t, r, "safe message", attr, slog.String(slogSiblingKey, slogSiblingValue))
	if got[keyDetail] != defaultMask || got[slogSiblingKey] != slogSiblingValue {
		t.Error("encoded overflow lost its replacement or sibling")
	}
}

func TestSlogOmitsValueWithoutSafeFallback(t *testing.T) {
	t.Parallel()
	r := New(Options{
		Mask:   slogUnsafeConfigMask,
		Values: []string{slogEncodedOverflow, `"` + slogUnsafeConfigMask + `"`, `"***"`},
	})
	attr := slog.String(keyDetail, strings.Repeat("q", maxValueBytes+1))
	if got := slogParityAttr(t, r, attr); !got.Equal(slog.Attr{}) {
		t.Error("unsafe value reached the wrapped handler")
	}
	got := slogParityJSON(t, r, "safe message", attr, slog.String(slogSiblingKey, slogSiblingValue))
	if _, found := got[keyDetail]; found || got[slogSiblingKey] != slogSiblingValue {
		t.Error("omission changed an unrelated member or forwarded the unsafe value")
	}
}

func TestHandlerLargeAnyValueShowsNoSecretAndIsNotEmpty(t *testing.T) {
	t.Parallel()
	registered := slogCanary(t, "{{canary:slog-large-any}}")
	r := New(Options{Values: []string{registered}})
	big := map[string]string{keyNote: registered + strings.Repeat("a", 2*sanitizeJSONMax)}
	for _, factory := range slogHandlerFactories() {
		var out bytes.Buffer
		slog.New(NewHandler(factory(&out, nil), r)).Info("large", slog.Any(keyDetail, big))
		checkSlogOutput(t, out.String(), []string{registered}, []string{keyDetail, "[truncated"})
	}
}

func TestSlogCredentialFoldingIsASCII(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	const value = "{{canary:fold}}"
	for key, masked := range map[string]bool{
		"PaSsWoRd": true, "X-API-KEY": true, "pa\u017fsword": false, "x-api-\u212aey": false,
	} {
		attr := slog.Attr{Value: slog.StringValue(value)}
		attr.Key = key
		outputs := []string{
			r.Redact(key + "=" + value),
			r.Redact(`{"` + key + `":"` + value + `"}`),
			slogParityAttr(t, r, attr).Value.String(),
		}
		for _, output := range outputs {
			if strings.Contains(output, value) == masked {
				t.Errorf("key %q did not match expected mask=%v", key, masked)
			}
		}
	}
}

func FuzzSlogRegisteredText(f *testing.F) {
	r := valueRedactor()
	for _, seed := range []string{"ordinary text", "note \"quoted\"", "\xff", "new\nline"} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, input string) {
		if len(input) > 4096 {
			t.Skip("separate tests cover the size cutoffs")
		}
		value := "prefix " + input + " " + valueFixture
		got := slogParityJSON(t, r, value, slog.String(keyDetail, value))
		if want := r.Redact(value); utf8.ValidString(want) && got["msg"] != want {
			t.Error("message differs from Redact after JSON encoding")
		}
		if text, ok := got[keyDetail]; !ok || r.ContainsValue(text) {
			t.Error("registered text remains or the ordinary key is missing")
		}
	})
}

func slogParityJSON(
	t *testing.T,
	r *Redactor,
	message string,
	attrs ...slog.Attr,
) map[string]string {
	t.Helper()
	var out bytes.Buffer
	h := NewHandler(slog.NewJSONHandler(&out, nil), r)
	logSlogParityRecord(t, h, message, attrs)
	got := make(map[string]string)
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	return got
}

func slogParityAttr(t *testing.T, r *Redactor, attr slog.Attr) slog.Attr {
	t.Helper()
	var captured slog.Attr
	next := slogParityCapture{capture: func(record slog.Record) {
		record.Attrs(func(a slog.Attr) bool {
			captured = a
			return false
		})
	}}
	logSlogParityRecord(t, NewHandler(next, r), "test", []slog.Attr{attr})
	return captured
}

func logSlogParityRecord(t *testing.T, h slog.Handler, message string, attrs []slog.Attr) {
	t.Helper()
	record := slog.NewRecord(time.Time{}, slog.LevelInfo, message, 0)
	record.AddAttrs(attrs...)
	if err := h.Handle(context.Background(), record); err != nil {
		t.Fatal(err)
	}
}

type slogParityCapture struct{ capture func(slog.Record) }

func (slogParityCapture) Enabled(context.Context, slog.Level) bool { return true }
func (h slogParityCapture) Handle(_ context.Context, record slog.Record) error {
	h.capture(record)
	return nil
}
func (h slogParityCapture) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h slogParityCapture) WithGroup(string) slog.Handler      { return h }
