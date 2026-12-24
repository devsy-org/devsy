package redact

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func checkCorpusByteOutput(t *testing.T, c *corpusCase, output string) {
	t.Helper()
	if (c.Mode != corpusValueMode && c.Mode != "attr") || len(c.MustNotContain) == 0 {
		return
	}
	if !json.Valid([]byte(output)) {
		t.Fatal("invalid corpus JSON output")
	}
	fields, err := corpusJSONStringValues(output)
	if err != nil {
		t.Fatal(err)
	}
	for _, canary := range c.MustNotContain {
		if slices.ContainsFunc(
			fields,
			func(field string) bool { return corpusByteFieldContains(field, canary) },
		) {
			t.Errorf("canary %q leaked in the JSON byte value", canary)
		}
	}
}

// corpusJSONStringValues preserves every string value, including those under
// repeated object keys. Input is already checked by json.Valid.
func corpusJSONStringValues(output string) ([]string, error) {
	decoder := json.NewDecoder(strings.NewReader(output))
	decoder.UseNumber()
	var fields []string
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return fields, nil
		}
		if err != nil {
			return nil, err
		}
		if value, ok := token.(string); ok && !corpusJSONKey(output[decoder.InputOffset():]) {
			fields = append(fields, value)
		}
	}
}

// A string token in valid JSON is a key exactly when a colon follows it.
func corpusJSONKey(rest string) bool {
	return strings.HasPrefix(strings.TrimLeft(rest, " \n\r\t"), ":")
}

func corpusByteFieldContains(field, canary string) bool {
	if strings.Contains(field, canary) {
		return true
	}
	raw, err := base64.StdEncoding.DecodeString(field)
	if err == nil && strings.Contains(string(raw), canary) {
		return true
	}
	for offset := range 3 {
		// Only compare base64 characters whose bits all come from the canary.
		form := encodeAligned(base64.StdEncoding, canary, offset, true)
		if form != "" && strings.Contains(field, form) {
			return true
		}
	}
	return false
}

// corpusStruct contains plain fields and a byte slice.
type corpusStruct struct {
	User     string `json:"user"`
	Password string `json:"password"`
	Note     string `json:"note"`
	Body     []byte `json:"body"`
}

type panicError struct{}

func (*panicError) Error() string { panic("broken Error method") }

type nilError struct{ text string }

func (e *nilError) Error() string { return e.text }

type nilStringer struct{ text string }

func (s *nilStringer) String() string { return s.text }

type textStringer string

func (textStringer) String() string { panic("String must not be called") }

func (c *corpusCase) buildValue(t *testing.T, input string) any {
	t.Helper()
	spec, err := parseValueSpec(c.Value)
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := textValue(spec.Type, input); ok {
		return v
	}
	raw, err := json.Marshal(spec.JSON)
	if err != nil {
		t.Fatal(err)
	}
	return withExtras(decodeValue(t, spec.Type, raw), &spec)
}

// withExtras adds the byte-slice and padding fields of a spec to a decoded
// value, which JSON cannot express.
func withExtras(value any, spec *valueSpec) any {
	switch v := value.(type) {
	case map[string]any:
		for key, text := range spec.Bytes {
			v[key] = []byte(text)
		}
		if spec.Pad != nil {
			v[spec.Pad.Key] = strings.Repeat("z", spec.Pad.Bytes)
		}
	case *corpusStruct:
		v.Body = []byte(spec.Bytes["body"])
	}
	return value
}

func textValue(kind, input string) (any, bool) {
	build, ok := textValueBuilders[kind]
	if !ok {
		return nil, false
	}
	return build(input), true
}

var textValueBuilders = map[string]func(string) any{
	"string":       func(s string) any { return s },
	"bytes":        func(s string) any { return []byte(s) },
	"raw_json":     func(s string) any { return json.RawMessage(s) },
	"error":        func(s string) any { return errors.New(s) },
	"error_panics": func(string) any { return &panicError{} },
	"typed_nil_error": func(string) any {
		var e *nilError
		return error(e)
	},
	"typed_nil_stringer": func(string) any {
		var s *nilStringer
		return s
	},
	"stringer": func(s string) any { return textStringer(s) },
}

func decodeValue(t *testing.T, kind string, raw []byte) any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var target any
	switch kind {
	case "map":
		target = &map[string]any{}
	case "string_map":
		target = &map[string]string{}
	case "slice":
		target = &[]any{}
	case "struct":
		target = &corpusStruct{}
	case "http_header":
		target = &http.Header{}
	default:
		t.Fatalf("unknown value type %q", kind)
	}
	if err := decoder.Decode(target); err != nil {
		t.Fatal(err)
	}
	return derefValue(target)
}

func derefValue(target any) any {
	switch p := target.(type) {
	case *map[string]any:
		return *p
	case *map[string]string:
		return *p
	case *[]any:
		return *p
	case *corpusStruct:
		return p
	case *http.Header:
		return *p
	}
	return target
}

func encodeNoEscape(t *testing.T, v any) string {
	t.Helper()
	var out strings.Builder
	encoder := json.NewEncoder(&out)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(v); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(out.String(), "\n")
}

func runValueMode(t *testing.T, c *corpusCase, r *Redactor, input string) string {
	t.Helper()
	return encodeNoEscape(t, r.redactValue(c.buildValue(t, input)))
}

func runAttrMode(t *testing.T, c *corpusCase, r *Redactor, input string) string {
	t.Helper()
	var out bytes.Buffer
	handler := NewHandler(slog.NewJSONHandler(&out, nil), r)
	for _, group := range c.Groups {
		handler = handler.WithGroup(group)
	}
	message := c.Message
	if message == "" {
		message = "event"
	}
	record := slog.NewRecord(time.Time{}, slog.LevelInfo, message, 0)
	attr := slog.Attr{Value: slog.AnyValue(c.buildValue(t, input))}
	attr.Key = c.Key
	record.AddAttrs(attr)
	if err := handler.Handle(t.Context(), record); err != nil {
		t.Fatal(err)
	}
	return out.String()
}

func TestCorpusByteFieldContains(t *testing.T) {
	t.Parallel()
	const canary = "synthetic-byte-canary"
	if !corpusByteFieldContains("prefix "+canary, canary) {
		t.Error("missed raw byte content")
	}
	for offset := range 3 {
		body := strings.Repeat("x", offset) + canary + "tail"
		encoded := base64.StdEncoding.EncodeToString([]byte(body))
		if !corpusByteFieldContains(encoded, canary) {
			t.Errorf("missed complete base64 at alignment %d", offset)
		}
		if !corpusByteFieldContains("field: "+encoded, canary) {
			t.Errorf("missed embedded base64 at alignment %d", offset)
		}
	}
	safe := base64.StdEncoding.EncodeToString([]byte("public content"))
	if corpusByteFieldContains(safe, canary) {
		t.Error("matched unrelated base64")
	}
}

func TestCorpusJSONStringValues(t *testing.T) {
	t.Parallel()
	const canary = "synthetic-nested-canary"
	encoded := base64.StdEncoding.EncodeToString([]byte("x" + canary + "tail"))
	data := `{"nested":[{"body":"` + encoded + `","body":"retained"}],"` + encoded + `" : 0}`
	got, err := corpusJSONStringValues(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !corpusByteFieldContains(got[0], canary) || got[1] != "retained" {
		t.Fatalf("got %q, want both nested values and no keys", got)
	}
}
