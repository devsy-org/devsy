package log

import (
	"bytes"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"sync"

	"github.com/devsy-org/devsy/internal/secretmask"
	"github.com/devsy-org/devsy/logging/redact"
)

var envelopeKeys = []string{"ts", "time", "level", "msg", "message", "caller", "stacktrace"}

func extraFields(line []byte, envelope jsonLine) map[string]any {
	var fields map[string]any
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.UseNumber()
	if err := decoder.Decode(&fields); err != nil {
		return nil
	}
	for _, key := range envelopeKeys {
		delete(fields, key)
	}
	if _, ok := envelope.Error.(string); ok {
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
	if len(fields) == 0 {
		return nil
	}
	data, err := json.Marshal(fields)
	if err != nil {
		return nil
	}
	masked := m.known.Redact(m.environment().RedactDiagnostic(string(data)))
	var safe map[string]any
	decoder := json.NewDecoder(bytes.NewReader([]byte(masked)))
	decoder.UseNumber()
	if err := decoder.Decode(&safe); err != nil {
		return nil
	}
	keysAndValues := make([]any, 0, 2*len(safe))
	for _, key := range slices.Sorted(maps.Keys(safe)) {
		keysAndValues = append(keysAndValues, key, plainValue(safe[key]))
	}
	return keysAndValues
}

func plainValue(value any) any {
	number, ok := value.(json.Number)
	if !ok {
		return value
	}
	if whole, err := number.Int64(); err == nil {
		return whole
	}
	if fraction, err := number.Float64(); err == nil {
		return fraction
	}
	return number
}
