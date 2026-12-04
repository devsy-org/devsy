package diagnosticredact

import (
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/devsy-org/devsy/logging/redact"
)

func Records(redactor *redact.Redactor, value string) string {
	if redactor == nil {
		return value
	}
	value = redactor.RedactRegistered(value)
	m := newRecordMasker(redactor, len(value))
	if len(value) <= maxStructuredRecordBytes && m.validJSON(value) {
		return m.wholeRecord(value)
	}
	return m.maskRecords(value)
}

type recordMasker struct {
	redactor   *redact.Redactor
	output     strings.Builder
	scanBudget int64
	parse      parseAllowance
}

func newRecordMasker(redactor *redact.Redactor, size int) *recordMasker {
	return &recordMasker{
		redactor:   redactor,
		scanBudget: int64(maxStructuredRecordBytes)*16 + int64(size)*scanBudgetPerByte,
		parse:      parseAllowance{remaining: maxStructuredParseBytes},
	}
}

func (m *recordMasker) maskRecords(value string) string {
	m.maskTextAndRecords(value)
	return m.output.String()
}

func (m *recordMasker) validJSON(value string) bool {
	return mightParseJSON(strings.Trim(value, " \t\r\n")) &&
		m.parse.take(len(value)) && json.Valid([]byte(value))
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
		return looksLikeJSONList(value[1:], decodeListScalar)
	case '"':
		return true
	default:
		return false
	}
}

func looksLikeJSONList(rest string, decode func(string) (int, error)) bool {
	rest = strings.TrimLeft(rest, " \t\r\n")
	if rest == "" || strings.ContainsRune(`{[]"`, rune(rest[0])) {
		return true
	}
	if !strings.ContainsRune(`-0123456789tfn`, rune(rest[0])) {
		return false
	}
	end, err := decode(rest)
	if err != nil {
		return errors.Is(err, io.ErrUnexpectedEOF)
	}
	tail := strings.TrimLeft(rest[end:], " \t\r\n")
	return tail == "" || tail[0] == ',' || tail[0] == ']'
}

func decodeListScalar(text string) (int, error) {
	end, _, err := decodeJSONPrefix(text)
	return end, err
}

func decodeJSONPrefix(text string) (end, read int, err error) {
	reader := strings.NewReader(text)
	decoder := json.NewDecoder(reader)
	var record json.RawMessage
	err = decoder.Decode(&record)
	return int(decoder.InputOffset()), len(text) - reader.Len(), err
}

const (
	maxStructuredRecordBytes = 64 << 10
	maxStructuredRecordDepth = 10_000
	maxStructuredParseBytes  = 2 << 20
	minStructuredParseCharge = 512
	scanBudgetPerByte        = 64
	scalarBytes              = "0123456789abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ.+-_"
)

func bracketedProse(line string) bool {
	closing := "]"
	switch {
	case strings.HasPrefix(line, "["):
	case strings.HasPrefix(line, "{"):
		closing = "}"
	default:
		return false
	}
	end := strings.IndexAny(line[1:], closing+"\"[{\r\n")
	return end >= 0 && line[1+end] == closing[0]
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
	if strings.HasPrefix(prefix, `"`) || bracketedProse(prefix) {
		return 0
	}
	if m.reachesPastLine(prefix, err) {
		if end := m.publicLineBoundary(prefix, err); end > 0 {
			return end
		}
		return structuredRecordEnd(value)
	}
	return m.closedRecordLength(value, prefix)
}

func (m *recordMasker) publicLineBoundary(prefix string, err error) int {
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) || m.failedAtMask(prefix, syntax) || m.maskLedContainer(prefix) {
		return 0
	}
	offset := int(syntax.Offset) - 1
	if end := m.bareMemberBoundary(prefix, offset); end > 0 {
		return end
	}
	end := independentLineAt(prefix, offset)
	if end == 0 || m.endsInCredentialField(prefix[:end]) {
		return 0
	}
	return end
}

func (m *recordMasker) bareMemberBoundary(prefix string, offset int) int {
	if offset <= 0 || offset >= len(prefix) || prefix[offset] != ':' {
		return 0
	}
	start := strings.LastIndexAny(prefix[:offset], "\r\n") + 1
	if start == 0 {
		return 0
	}
	for _, edit := range m.redactor.DiagnosticFieldEdits(prefix[start:]) {
		if edit.Start >= offset-start {
			return boundaryAfterMember(prefix, start+edit.End)
		}
	}
	return 0
}

func boundaryAfterMember(prefix string, end int) int {
	rest := strings.TrimLeft(prefix[end:], " \t]}")
	if rest == "" || !strings.ContainsRune("\r\n", rune(rest[0])) {
		return 0
	}
	next := len(prefix) - len(rest) + 1
	if strings.HasPrefix(rest, "\r\n") {
		next++
	}
	return independentLineAt(prefix, next)
}

func independentLineAt(prefix string, pos int) int {
	if pos <= 0 || pos >= len(prefix) || !strings.ContainsRune("\r\n", rune(prefix[pos-1])) {
		return 0
	}
	if !startsDiagnosticWord(prefix[pos:]) {
		return 0
	}
	end := pos - 1
	if end > 0 && strings.HasSuffix(prefix[:pos], "\r\n") {
		end--
	}
	return end
}

func (m *recordMasker) endsInCredentialField(text string) bool {
	// Let the shared scanner recognize an empty field before declaring the
	// next line independent of the malformed container.
	probe := " x"
	if strings.Trim(m.redactor.Mask(), " \t") == "x" {
		probe = " y"
	}
	for _, edit := range m.redactor.DiagnosticFieldEdits(text + probe) {
		if edit.End > len(text) {
			return true
		}
	}
	return false
}

func startsDiagnosticWord(text string) bool {
	c := text[0] | 32
	return c >= 'a' && c <= 'z' && !strings.ContainsRune("tfn", rune(c))
}

func (m *recordMasker) reachesPastLine(prefix string, err error) bool {
	var syntax *json.SyntaxError
	if !errors.As(err, &syntax) {
		return false
	}
	pos := min(len(prefix), int(syntax.Offset))
	return strings.ContainsAny(prefix[:pos], "\r\n") || m.failedAtMask(prefix, syntax) ||
		m.maskLedContainer(prefix)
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
func (m *recordMasker) closedRecordLength(value, prefix string) int {
	if m.scanBudget < int64(len(value)) {
		m.scanBudget = 0
		return len(value)
	}
	end, ok := closingBracketEnd(value)
	if !ok {
		m.scanBudget -= int64(len(value))
		if line := strings.IndexAny(prefix, "\r\n"); line >= 0 {
			return line
		}
		if len(prefix) < len(value) {
			return len(value)
		}
		return len(prefix)
	}
	m.scanBudget -= int64(end)
	return end
}

// structured also accepts a list or object whose first element was a registered
// value that is now the mask marker, so it is still framed as one record.
func (m *recordMasker) structured(candidate string) bool {
	window := candidate[:min(len(candidate), maxStructuredRecordBytes)]
	if window[0] == '[' {
		return looksLikeJSONList(window[1:], m.decodeCandidate) || m.maskLedContainer(candidate)
	}
	return LooksLikeStructuredJSON(window) || m.maskLedContainer(candidate)
}

// maskLedContainer reports a list or object that opens with a masked scalar and
// then a JSON delimiter. Requiring the delimiter keeps unclosed prose such as
// "[*** workers" out.
func (m *recordMasker) maskLedContainer(candidate string) bool {
	mask := m.redactor.Mask()
	if mask == "" || candidate == "" || (candidate[0] != '[' && candidate[0] != '{') {
		return false
	}
	window := candidate[1:min(len(candidate), maxStructuredRecordBytes)]
	value := strings.TrimLeft(window, " \t\r\n")
	after, found := maskedScalarEnd(candidate[len(window)+1-len(value):], mask, len(value))
	if !found {
		return false
	}
	after = strings.TrimLeft(after, " \t")
	return after == "" || strings.ContainsRune(",]}:\"{[\r\n", rune(after[0]))
}

// maskedScalarEnd skips a leading bare scalar in which a registered value was
// masked, including when the value covered only part of a number.
func maskedScalarEnd(value, mask string, maxStart int) (string, bool) {
	if maxStart == 0 {
		return value, false
	}
	if after, ok := strings.CutPrefix(value, mask); ok {
		return maskedScalarTail(after, mask), true
	}
	if value == "" || !strings.ContainsRune("-0123456789", rune(value[0])) {
		return value, false
	}
	limit := scalarLength(value[:maxStart])
	window := value[:limit+min(len(value)-limit, len(mask))]
	at := strings.Index(window, mask)
	if at < 0 || at > limit || at >= maxStart {
		return value, false
	}
	return maskedScalarTail(value[at+len(mask):], mask), true
}

func maskedScalarTail(text, mask string) string {
	for len(text) > 0 {
		if rest, ok := strings.CutPrefix(text, mask); ok {
			text = rest
		} else if size := scalarLength(text); size > 0 {
			text = text[size:]
		} else {
			break
		}
	}
	return text
}

func scalarLength(text string) int {
	for pos := range len(text) {
		if strings.IndexByte(scalarBytes, text[pos]) < 0 {
			return pos
		}
	}
	return len(text)
}

func (m *recordMasker) structuredRecord(value string) (int, bool) {
	limit := min(len(value), maxStructuredRecordBytes)
	prefix := value[:limit]
	end, err := m.decodeCandidate(prefix)
	if m.parse.empty() {
		return 0, false
	}
	if err != nil {
		return m.malformedRecordLength(value, prefix, err), false
	}
	if prefix[0] == '"' && quotedMember(value[end:]) {
		return 0, false
	}
	return end, true
}

func (m *recordMasker) decodeCandidate(text string) (int, error) {
	limit := min(len(text), m.parse.remaining/decoderPasses)
	if limit == 0 {
		m.parse.remaining = 0
		return 0, io.ErrUnexpectedEOF
	}
	end, read, err := decodeJSONPrefix(text[:limit])
	// An artificial EOF cannot establish where a candidate ends.
	if limit < len(text) && read == limit && (end == 0 || end == limit) {
		m.parse.remaining = 0
		return 0, io.ErrUnexpectedEOF
	}
	// Charge decoder setup even for tiny records.
	m.parse.take(max(decoderPasses*read, minStructuredParseCharge))
	return end, err
}
