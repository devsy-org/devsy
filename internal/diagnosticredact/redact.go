package diagnosticredact

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"strings"

	"github.com/devsy-org/devsy/logging/redact"
)

var errParseAllowance = errors.New("diagnostic JSON parse allowance exhausted")

func EnvironmentRecord(value string) string {
	return RecordWithEnvironment(os.Environ(), value)
}

func RecordWithEnvironment(environment []string, value string) string {
	return Record(redact.New(redact.Options{Environment: environment}), value)
}

func Record(redactor *redact.Redactor, value string) string {
	if redactor == nil {
		return value
	}
	if len(value) > maxStructuredParseBytes {
		return redactor.Mask()
	}
	value = redactor.RedactRegistered(value)
	m := newRecordMasker(redactor, len(value))
	return m.maskCompleteInput(value)
}

func (m *recordMasker) maskCompleteInput(value string) string {
	// Leave room for both final sanitizers while framing inline records.
	reserved := 2 * sharedParseCharge(value)
	if !m.parse.take(reserved) {
		return m.redactor.Mask()
	}
	if len(value) > maxStructuredRecordBytes || !m.validJSON(value) {
		value = m.maskRecords(value)
	}
	m.parse.remaining += reserved
	return m.wholeRecord(value)
}

func (m *recordMasker) wholeRecord(value string) string {
	if !m.parse.take(2 * sharedParseCharge(value)) {
		return m.redactor.Mask()
	}
	conservative := m.redactor.Redact(value)
	folded := m.redactor.RedactDiagnostic(value)
	switch {
	case conservative == value || conservative == folded:
		return folded
	case folded == value:
		return conservative
	default:
		return m.reconcileRecord(value, conservative, folded)
	}
}

func (m *recordMasker) reconcileRecord(value, conservative, folded string) string {
	if m.validJSON(value) {
		return m.reconcileObjects(conservative, folded)
	}
	if m.parse.empty() {
		return m.redactor.Mask()
	}
	return m.reconcileText(conservative, folded)
}

func Stream(redactor *redact.Redactor) *redact.Stream {
	return redact.NewDiagnosticStream(redactor)
}

func (m *recordMasker) reconcileText(left, right string) string {
	prefix, suffix := sharedEdges(left, right)
	start, end := left[:prefix], left[len(left)-suffix:]
	marker := m.redactor.Mask()
	if strings.HasSuffix(start, marker) || strings.HasPrefix(end, marker) {
		marker = ""
	}
	masked := strings.ToValidUTF8(start+marker+end, "\uFFFD")
	if m.completeMaskIsStable(masked) {
		return masked
	}
	return m.redactor.Mask()
}

func sharedEdges(left, right string) (int, int) {
	limit := min(len(left), len(right))
	prefix := 0
	for prefix < limit && left[prefix] == right[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < limit-prefix && left[len(left)-1-suffix] == right[len(right)-1-suffix] {
		suffix++
	}
	return prefix, suffix
}

func (m *recordMasker) reconcileObjects(conservative, folded string) string {
	mask, _ := json.Marshal(m.redactor.Mask())
	left, right := m.decodeObject(conservative), m.decodeObject(folded)
	if left == nil || right == nil {
		return string(mask)
	}
	for key, value := range left {
		next, present := right[key]
		if !present {
			delete(left, key)
		} else if !bytes.Equal(value, next) {
			left[key] = mask
		}
	}
	merged, err := m.marshalObject(left)
	if err != nil || !m.completeMaskIsStable(string(merged)) {
		return string(mask)
	}
	return string(merged)
}

func (m *recordMasker) completeMaskIsStable(value string) bool {
	charge := sharedParseCharge(value)
	return m.parse.take(charge) && m.redactor.Redact(value) == value &&
		m.parse.take(charge) && m.redactor.RedactDiagnostic(value) == value
}

func (m *recordMasker) decodeObject(value string) map[string]json.RawMessage {
	var result map[string]json.RawMessage
	if len(value) > maxStructuredParseBytes/objectDecodePasses ||
		!m.parse.take(objectDecodePasses*len(value)) ||
		json.Unmarshal([]byte(value), &result) != nil {
		return nil
	}
	return result
}

func (m *recordMasker) marshalObject(value map[string]json.RawMessage) ([]byte, error) {
	// Marshal validates each retained RawMessage while compacting it.
	for _, field := range value {
		if !m.parse.take(len(field)) {
			return nil, errParseAllowance
		}
	}
	return json.Marshal(value)
}
