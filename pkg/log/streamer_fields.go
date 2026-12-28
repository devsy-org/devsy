package log

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"

	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/devsy-org/devsy/logging/redact"
)

var envelopeKeys = []string{"ts", "time", "level", "msg", "message", "caller", "stacktrace"}

func extraFields(line []byte, envelope jsonLine) map[string]any {
	fields, ok := decodeObject(line)
	if !ok {
		return nil
	}
	for _, key := range envelopeKeys {
		delete(fields, key)
	}
	if _, isText := envelope.Error.(string); isText {
		delete(fields, "error")
	}
	return fields
}

type fieldMasker struct {
	environment func() *redact.Redactor
	known       *secretmask.Redactor
}

func newFieldMasker(known *secretmask.Redactor) fieldMasker {
	return fieldMasker{
		environment: sync.OnceValue(func() *redact.Redactor {
			return redact.New(redact.Options{Environment: os.Environ()})
		}),
		known: known,
	}
}

func (m fieldMasker) keysAndValues(fields map[string]any) []any {
	masked, ok := m.mask(fields)
	if !ok {
		return nil
	}
	keysAndValues := make([]any, 0, 2*len(masked))
	for _, key := range slices.Sorted(maps.Keys(masked)) {
		keysAndValues = append(keysAndValues, key, plainValue(masked[key]))
	}
	return keysAndValues
}

func (m fieldMasker) mask(fields map[string]any) (map[string]any, bool) {
	if len(fields) == 0 {
		return nil, false
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return nil, false
	}
	redacted := m.known.Redact(m.environment().RedactDiagnostic(string(data)))
	safe, ok := decodeObject([]byte(redacted))
	if !ok {
		return nil, false
	}
	masked, ok := m.maskDecoded(safe).(map[string]any)
	return masked, ok
}

func (m fieldMasker) capturedLine(line string) string {
	fields, ok := decodeObject([]byte(line))
	if !ok {
		return m.known.Redact(line)
	}
	original, originalErr := json.Marshal(fields)
	masked, ok := m.mask(fields)
	if !ok {
		return m.known.Redact(line)
	}
	safe, err := json.Marshal(masked)
	if originalErr != nil || err != nil || bytes.Equal(original, safe) {
		return m.known.Redact(line)
	}
	return string(safe)
}

func decodeObject(data []byte) (map[string]any, bool) {
	var object map[string]any
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	if err := decoder.Decode(&object); err != nil {
		return nil, false
	}
	return object, true
}

func (m fieldMasker) maskDecoded(value any) any {
	switch typed := value.(type) {
	case string:
		return m.known.Redact(typed)
	case []any:
		masked := make([]any, len(typed))
		for i, item := range typed {
			masked[i] = m.maskDecoded(item)
		}
		return masked
	case map[string]any:
		masked := make(map[string]any, len(typed))
		for key, item := range typed {
			masked[m.known.Redact(key)] = m.maskDecoded(item)
		}
		return masked
	default:
		return value
	}
}

func plainValue(value any) any {
	number, ok := value.(json.Number)
	if !ok {
		return value
	}
	if whole, err := number.Int64(); err == nil {
		return whole
	}
	if !strings.ContainsAny(number.String(), ".eE") {
		return unsignedValue(number)
	}
	if fraction, err := number.Float64(); err == nil {
		return fraction
	}
	return number
}

func unsignedValue(number json.Number) any {
	if unsigned, err := strconv.ParseUint(number.String(), 10, 64); err == nil {
		return unsigned
	}
	return number
}
