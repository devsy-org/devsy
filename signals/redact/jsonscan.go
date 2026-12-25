package redact

// maxScanDepth bounds the work a hostile prefix of brackets can cause. A
// record nested deeper is treated as malformed and masked.
const maxScanDepth = 128

type scanState uint8

const (
	scanIdle scanState = iota
	scanValue
	scanValueOrEnd
	scanKeyOrEnd
	scanKey
	scanColon
	scanAfter
	scanString
	scanLiteral
	scanNumber
)

type scanStatus uint8

const (
	statusIdle scanStatus = iota
	statusOpen
	statusDone
	statusInvalid
)

// jsonScanner checks bytes one at a time against the JSON grammar. It keeps
// only a bracket stack, so it can run across stream writes and past any size
// limit. It starts on { or [ and ends when the matching bracket closes.
type jsonScanner struct {
	state      scanState
	stack      []byte
	key        bool
	escape     bool
	hex        uint8
	literal    string
	number     numberState
	structured bool
	// memberDepth is the nesting depth of the container that holds the
	// string that made the record structured.
	memberDepth int
	tooDeep     bool
	// exposed is set when the grammar broke inside a value or an array.
	exposed bool
}

// inValueOrArray reports a position where a stray string may be a secret: in
// an array or inside a value, not between object members.
func (s *jsonScanner) inValueOrArray() bool {
	between := s.state == scanKey || s.state == scanKeyOrEnd
	between = between || s.state == scanColon || s.state == scanAfter
	if between {
		return len(s.stack) > 0 && s.top() == '['
	}
	return true
}

func (s *jsonScanner) open() bool {
	return s.state != scanIdle
}

func (s *jsonScanner) reset() {
	*s = jsonScanner{stack: s.stack[:0]}
}

// feed advances the scanner. After statusInvalid the scanner is idle and
// structured reports whether the bytes looked like a JSON record before they
// failed (a string was seen in a container that is still open).
func (s *jsonScanner) feed(c byte) scanStatus {
	var status scanStatus
	switch s.state {
	case scanIdle:
		status = s.feedIdle(c)
	case scanString:
		status = s.feedString(c)
	case scanLiteral:
		status = s.feedLiteral(c)
	case scanNumber:
		status = s.feedNumber(c)
	default:
		status = s.feedStructure(c)
	}
	if status == statusInvalid {
		s.exposed = s.inValueOrArray()
		s.state, s.stack = scanIdle, s.stack[:0]
	}
	return status
}

func isJSONSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\r' || c == '\n'
}

func (s *jsonScanner) feedIdle(c byte) scanStatus {
	if c == '{' || c == '[' {
		return s.push(c)
	}
	return statusIdle
}

func (s *jsonScanner) push(c byte) scanStatus {
	if len(s.stack) >= maxScanDepth {
		s.tooDeep = true
		return statusInvalid
	}
	s.stack = append(s.stack, c)
	s.state = scanValueOrEnd
	if c == '{' {
		s.state = scanKeyOrEnd
	}
	return statusOpen
}

// noteString marks the record structured at its first string. A record whose
// strings all sit in objects that already closed is not structured again; a
// closed array keeps it, since a bare string in an array may be a secret.
func (s *jsonScanner) noteString() {
	if !s.structured {
		s.structured, s.memberDepth = true, len(s.stack)
	}
}

func (s *jsonScanner) closeBracket() scanStatus {
	closed := s.top()
	s.stack = s.stack[:len(s.stack)-1]
	if s.structured && closed == '{' && len(s.stack) < s.memberDepth {
		s.structured = false
	}
	if len(s.stack) == 0 {
		s.state = scanIdle
		return statusDone
	}
	s.state = scanAfter
	return statusOpen
}

func (s *jsonScanner) top() byte {
	return s.stack[len(s.stack)-1]
}

func (s *jsonScanner) feedStructure(c byte) scanStatus {
	if isJSONSpace(c) {
		return statusOpen
	}
	switch s.state {
	case scanValue, scanValueOrEnd:
		return s.startValue(c)
	case scanKeyOrEnd:
		if c == '}' {
			return s.closeBracket()
		}
		return s.startKey(c)
	case scanKey:
		return s.startKey(c)
	case scanColon:
		return s.expect(c, ':', scanValue)
	default:
		return s.afterValue(c)
	}
}

func (s *jsonScanner) expect(c, want byte, next scanState) scanStatus {
	if c != want {
		return statusInvalid
	}
	s.state = next
	return statusOpen
}

func (s *jsonScanner) startKey(c byte) scanStatus {
	if c != '"' {
		return statusInvalid
	}
	s.beginString(true)
	return statusOpen
}

func (s *jsonScanner) beginString(key bool) {
	s.state, s.key = scanString, key
	s.noteString()
}

func (s *jsonScanner) startValue(c byte) scanStatus {
	switch c {
	case '"':
		s.beginString(false)
	case '{', '[':
		return s.push(c)
	case ']':
		if s.state == scanValueOrEnd && s.top() == '[' {
			return s.closeBracket()
		}
		return statusInvalid
	case 't', 'f', 'n':
		s.state, s.literal = scanLiteral, literalTail(c)
	default:
		return s.startNumber(c)
	}
	return statusOpen
}

func literalTail(c byte) string {
	switch c {
	case 't':
		return "true"[1:]
	case 'f':
		return "false"[1:]
	}
	return "null"[1:]
}

func (s *jsonScanner) startNumber(c byte) scanStatus {
	switch {
	case c == '-':
		s.number = numSign
	case c == '0':
		s.number = numZero
	case c >= '1' && c <= '9':
		s.number = numInt
	default:
		return statusInvalid
	}
	s.state = scanNumber
	return statusOpen
}

func (s *jsonScanner) afterValue(c byte) scanStatus {
	switch {
	case c == ',' && s.top() == '{':
		s.state = scanKey
	case c == ',':
		s.state = scanValue
	case c == '}' && s.top() == '{', c == ']' && s.top() == '[':
		return s.closeBracket()
	default:
		return statusInvalid
	}
	return statusOpen
}

func (s *jsonScanner) feedString(c byte) scanStatus {
	switch {
	case s.hex > 0:
		return s.feedHex(c)
	case s.escape:
		return s.feedEscape(c)
	case c == '\\':
		s.escape = true
	case c == '"':
		s.state = scanAfter
		if s.key {
			s.state = scanColon
		}
	case c < 0x20:
		return statusInvalid
	}
	return statusOpen
}

func (s *jsonScanner) feedHex(c byte) scanStatus {
	if !isHexDigit(c) {
		return statusInvalid
	}
	s.hex--
	return statusOpen
}

func (s *jsonScanner) feedEscape(c byte) scanStatus {
	s.escape = false
	if c == 'u' {
		s.hex = 4
	} else if !isSimpleEscape(c) {
		return statusInvalid
	}
	return statusOpen
}

func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func isSimpleEscape(c byte) bool {
	switch c {
	case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
		return true
	}
	return false
}

func (s *jsonScanner) feedLiteral(c byte) scanStatus {
	if c != s.literal[0] {
		return statusInvalid
	}
	s.literal = s.literal[1:]
	if s.literal == "" {
		s.state = scanAfter
	}
	return statusOpen
}

func (s *jsonScanner) feedNumber(c byte) scanStatus {
	if next := s.number.next(c); next != numNone {
		s.number = next
		return statusOpen
	}
	if !s.number.terminal() {
		return statusInvalid
	}
	s.state = scanAfter
	return s.feedStructure(c)
}

type numberState uint8

const (
	numNone numberState = iota
	numSign
	numZero
	numInt
	numDot
	numFrac
	numExp
	numExpSign
	numExpDigit
)

func (n numberState) terminal() bool {
	return n == numZero || n == numInt || n == numFrac || n == numExpDigit
}

func (n numberState) next(c byte) numberState {
	switch n {
	case numSign:
		return afterSign(c)
	case numZero:
		return fractionOrExponent(c)
	case numExp:
		return exponentStart(c)
	case numNone:
		return numNone
	default:
		return n.nextAfterDigits(c)
	}
}

// nextAfterDigits handles the states where a run of digits may continue.
func (n numberState) nextAfterDigits(c byte) numberState {
	switch n {
	case numInt:
		return digitOr(c, numInt, fractionOrExponent(c))
	case numDot:
		return digitOr(c, numFrac, numNone)
	case numFrac:
		return digitOr(c, numFrac, exponentOnly(c))
	case numExpSign, numExpDigit:
		return digitOr(c, numExpDigit, numNone)
	default:
		return numNone
	}
}

func digitOr(c byte, onDigit, otherwise numberState) numberState {
	if c >= '0' && c <= '9' {
		return onDigit
	}
	return otherwise
}

func exponentStart(c byte) numberState {
	if c == '+' || c == '-' {
		return numExpSign
	}
	return digitOr(c, numExpDigit, numNone)
}

func afterSign(c byte) numberState {
	if c == '0' {
		return numZero
	}
	if c >= '1' && c <= '9' {
		return numInt
	}
	return numNone
}

func fractionOrExponent(c byte) numberState {
	if c == '.' {
		return numDot
	}
	return exponentOnly(c)
}

func exponentOnly(c byte) numberState {
	if c == 'e' || c == 'E' {
		return numExp
	}
	return numNone
}
