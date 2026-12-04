package diagnosticredact

import (
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/devsy-org/devsy/logging/redact"
)

func mainRecords(redactor *redact.Redactor, value string) string {
	if redactor == nil {
		return value
	}
	value = redactor.RedactRegistered(value)
	if validJSON(value) {
		return wholeRecord(redactor, value)
	}
	return maskRecords(redactor, value)
}

// recordMasker bounds the bracket scans that look for the end of a record that
// stopped decoding, so repeated malformed openers cannot make framing quadratic.
type recordMasker struct {
	redactor   *redact.Redactor
	output     strings.Builder
	scanBudget int64
}

func maskRecords(redactor *redact.Redactor, value string) string {
	masker := &recordMasker{
		redactor:   redactor,
		scanBudget: int64(maxStructuredRecordBytes)*16 + int64(len(value))*scanBudgetPerByte,
	}
	for value != "" {
		candidate := strings.TrimLeft(value, " \t")
		if PossiblyStructuredRecord(StructuredRecordPrefix(candidate), redactor.Mask()) {
			indent := value[:len(value)-len(candidate)]
			consumed := masker.maskStructuredRecord(indent, candidate)
			if consumed > 0 {
				value = candidate[consumed:]
				continue
			}
		}
		record, separator, rest := splitDiagnosticRecord(value)
		if validJSON(record) {
			record = wholeRecord(redactor, record)
		}
		masker.output.WriteString(record)
		masker.output.WriteString(separator)
		value = rest
	}
	return masker.output.String()
}

// validJSON skips the decoder for empty input, which is never valid JSON and
// is the common case for runs of blank records.
func validJSON(value string) bool {
	return value != "" && json.Valid([]byte(value))
}

func splitDiagnosticRecord(value string) (record, separator, rest string) {
	end := strings.IndexAny(value, "\r\n")
	if end < 0 {
		return value, "", ""
	}
	next := end + 1
	if strings.HasPrefix(value[end:], "\r\n") {
		next++
	}
	return value[:end], value[end:next], value[next:]
}

func LooksLikeStructuredJSON(value string) bool {
	value = strings.TrimLeft(value, " \t")
	if value == "" {
		return false
	}
	switch value[0] {
	case '{':
		rest := strings.TrimLeft(value[1:], " \t\r\n")
		return rest == "" || rest[0] == '"' || rest[0] == '}'
	case '[':
		return looksLikeJSONList(strings.TrimLeft(value[1:], " \t\r\n"))
	case '"':
		return true
	default:
		return false
	}
}

func looksLikeJSONList(rest string) bool {
	if rest == "" || strings.ContainsRune(`{[]"`, rune(rest[0])) {
		return true
	}
	if !strings.ContainsRune(`-0123456789tfn`, rune(rest[0])) {
		return false
	}
	decoder := json.NewDecoder(strings.NewReader(rest))
	var first json.RawMessage
	if err := decoder.Decode(&first); err != nil {
		return errors.Is(err, io.ErrUnexpectedEOF)
	}
	tail := strings.TrimLeft(rest[int(decoder.InputOffset()):], " \t\r\n")
	return tail == "" || tail[0] == ',' || tail[0] == ']'
}

const (
	maxStructuredRecordBytes = 64 << 10
	maxStructuredRecordDepth = 10_000
	scanBudgetPerByte        = 64
	scalarBytes              = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ.+-_"
)

func bracketedProse(line string) bool {
	closing := byte(']')
	switch {
	case strings.HasPrefix(line, "["):
	case strings.HasPrefix(line, "{"):
		closing = '}'
	default:
		return false
	}
	end := strings.IndexByte(line, closing)
	return end > 0 && !strings.ContainsAny(line[1:end], `"[{`)
}

func structuredRecordEnd(value string) int {
	if value[0] == '"' {
		return 1 + bytesThroughClosingQuote(value[1:])
	}
	return bytesThroughClosingBracket(value)
}

func bytesThroughClosingQuote(value string) int {
	for i := 0; i < len(value); i++ {
		switch value[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(value)
}

func bytesThroughClosingBracket(value string) int {
	if end, ok := closingBracketEnd(value); ok {
		return end
	}
	return len(value)
}

func closingBracketEnd(value string) (int, bool) {
	var opening [maxStructuredRecordDepth]byte
	opening[0] = value[0]
	depth := 1
	for i := 1; i < len(value); i++ {
		switch c := value[i]; c {
		case '"':
			i += bytesThroughClosingQuote(value[i+1:])
		case '[', '{':
			if depth == len(opening) {
				return 0, false
			}
			opening[depth] = c
			depth++
		case ']', '}':
			depth--
			if !matchingBrackets(opening[depth], c) {
				return 0, false
			}
			if depth == 0 {
				return i + 1, true
			}
		}
	}
	return 0, false
}

func matchingBrackets(opening, closing byte) bool {
	return opening == '[' && closing == ']' || opening == '{' && closing == '}'
}

func (m *recordMasker) malformedRecordLength(value, prefix string, err error) int {
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return structuredRecordEnd(value)
	}
	line, _, _ := splitDiagnosticRecord(prefix)
	if strings.HasPrefix(line, `"`) || bracketedProse(line) {
		return 0
	}
	if m.reachesPastLine(value, prefix, err) {
		return structuredRecordEnd(value)
	}
	return m.closedRecordLength(value, len(line))
}

func (m *recordMasker) reachesPastLine(value, prefix string, err error) bool {
	line, _, _ := splitDiagnosticRecord(prefix)
	if len(line) == len(prefix) && len(prefix) < len(value) {
		return true
	}
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		return false
	}
	return syntax.Offset > int64(len(line)) || m.failedAtMask(prefix, syntax) ||
		maskLedContainer(prefix, m.redactor.Mask())
}

// failedAtMask reports a record that decoded fine before a registered value in
// it was masked, so its true extent is unknown and it is hidden through its end.
func (m *recordMasker) failedAtMask(prefix string, syntax *json.SyntaxError) bool {
	if syntax == nil || syntax.Offset < 1 || syntax.Offset > int64(len(prefix)) {
		return false
	}
	return strings.HasPrefix(prefix[syntax.Offset-1:], m.redactor.Mask())
}

// closedRecordLength hides a record that stopped decoding through its matching
// closing bracket, which can lie past the first line once a registered value
// was masked inside it. When the scan budget runs out it hides the rest.
func (m *recordMasker) closedRecordLength(value string, lineLength int) int {
	if m.scanBudget < int64(len(value)) {
		m.scanBudget = 0
		return len(value)
	}
	end, ok := closingBracketEnd(value)
	if !ok {
		m.scanBudget -= int64(len(value))
		return lineLength
	}
	m.scanBudget -= int64(end)
	return max(end, lineLength)
}

// StructuredRecordPrefix returns the byte window used to inspect record framing.
func StructuredRecordPrefix(candidate string) string {
	return candidate[:min(len(candidate), maxStructuredRecordBytes)]
}

// PossiblyStructuredRecord checks a left-trimmed record, including mask-led containers.
func PossiblyStructuredRecord(candidate, mask string) bool {
	return LooksLikeStructuredJSON(candidate) || maskLedContainer(candidate, mask)
}

// maskLedContainer reports a list or object that opens with a masked scalar and
// then a JSON delimiter. Requiring the delimiter keeps unclosed prose such as
// "[*** workers" out.
func maskLedContainer(candidate, mask string) bool {
	if mask == "" || candidate == "" || (candidate[0] != '[' && candidate[0] != '{') {
		return false
	}
	after, found := maskedScalarEnd(strings.TrimLeft(candidate[1:], " \t\r\n"), mask)
	if !found {
		return false
	}
	after = strings.TrimLeft(after, " \t")
	return after == "" || strings.ContainsRune(",]}:\"{[\r\n", rune(after[0]))
}

// maskedScalarEnd skips a leading bare scalar in which a registered value was
// masked, including when the value covered only part of a number.
func maskedScalarEnd(value, mask string) (string, bool) {
	masked := false
	for {
		if rest, ok := strings.CutPrefix(value, mask); ok {
			value, masked = rest, true
			continue
		}
		if value == "" || strings.IndexByte(scalarBytes, value[0]) < 0 {
			return value, masked
		}
		value = value[1:]
	}
}

func (m *recordMasker) maskStructuredRecord(indent, value string) int {
	prefix := StructuredRecordPrefix(value)
	decoder := json.NewDecoder(strings.NewReader(prefix))
	var record json.RawMessage
	if err := decoder.Decode(&record); err != nil {
		consumed := m.malformedRecordLength(value, prefix, err)
		if consumed > 0 {
			m.output.WriteString(m.redactor.Mask())
		}
		return consumed
	}
	end := int(decoder.InputOffset())
	m.output.WriteString(indent)
	m.output.WriteString(wholeRecord(m.redactor, string(record)))
	return end
}
