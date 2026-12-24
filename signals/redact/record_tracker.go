package redact

import "strings"

// recordTracker follows JSON records across stream writes, including after
// log prefixes. Bracketed text such as "[INFO]" stays ordinary text.
type recordTracker struct {
	scanner    jsonScanner
	deep       deepRecord
	bad        bool
	arrayValue bool
	continued  bool
	prev       byte
}

func (t *recordTracker) open() bool {
	return t.scanner.open() || t.deep.depth != 0
}

// With no open record or opener, feed would only update the previous byte.
func (t *recordTracker) skipPlain(text string) bool {
	if t.open() || strings.ContainsAny(text, "{[") {
		return false
	}
	if text != "" {
		t.prev = text[len(text)-1]
	}
	return true
}

func (t *recordTracker) feed(c byte) bool {
	prev := t.prev
	t.prev = c
	switch {
	case t.deep.depth != 0:
		t.deep.feed(c)
	case t.scanner.open():
		return t.feedJSON(c)
	case (c == '{' || c == '[') && prev != '"' && !t.bad:
		t.start(c)
	}
	return false
}

func (t *recordTracker) start(c byte) {
	t.scanner.reset()
	t.arrayValue = false
	t.scanner.feed(c)
}

func (t *recordTracker) retry(c byte) {
	if c == '{' || c == '[' {
		t.start(c)
	}
}

func (t *recordTracker) feedJSON(c byte) bool {
	arrayValue := t.afterArrayValue()
	logColon := t.logColon(c, arrayValue)
	switch t.scanner.feed(c) {
	case statusOpen:
		t.noteArrayValue()
	case statusInvalid:
		t.arrayValue = t.arrayValue || arrayValue
		return t.reject(c, logColon)
	default:
		return false
	}
	return false
}

func (t *recordTracker) logColon(c byte, arrayValue bool) bool {
	return c == ':' && arrayValue && !t.continued && len(t.scanner.stack) == 1
}

func (t *recordTracker) afterArrayValue() bool {
	s := &t.scanner
	return s.top() == '[' && (s.state == scanAfter || t.completeNumber())
}

func (t *recordTracker) reject(c byte, arrayColon bool) bool {
	if t.scanner.tooDeep {
		t.bad = true
		t.deep = deepRecord{depth: maxScanDepth + 1, last: c}
		return false
	}
	formed := t.formed()
	t.bad = t.bad || (formed && t.scanner.exposed && !arrayColon)
	return !t.bad
}

func (t *recordTracker) noteArrayValue() {
	s := &t.scanner
	if s.top() == '[' && (s.state == scanAfter || s.state == scanValue) {
		t.arrayValue = true
	}
}

func (t *recordTracker) formed() bool {
	return t.scanner.structured || t.arrayValue
}

func (t *recordTracker) finish() bool {
	bad := t.bad || t.incompleteValue()
	t.reset()
	return bad
}

func (t *recordTracker) incompleteValue() bool {
	s := &t.scanner
	if !s.open() || !s.inValueOrArray() {
		return false
	}
	return t.formed() || (s.top() == '[' && t.completeNumber())
}

func (t *recordTracker) completeNumber() bool {
	s := &t.scanner
	return s.state == scanNumber && s.number.terminal()
}

func (t *recordTracker) reset() {
	*t = recordTracker{scanner: jsonScanner{stack: t.scanner.stack[:0]}}
}

// deepRecord finds the end of a masked record without growing the stack.
type deepRecord struct {
	depth  int
	quote  byte
	escape bool
	last   byte
}

func (d *deepRecord) feed(c byte) {
	if d.quote != 0 {
		d.feedQuoted(c)
		return
	}
	if c == '"' || (c == '\'' && d.atToken()) {
		d.quote = c
	} else {
		d.bracket(c)
	}
	if !isJSONSpace(c) {
		d.last = c
	}
}

func (d *deepRecord) bracket(c byte) {
	switch c {
	case '{', '[':
		d.depth++
	case '}', ']':
		d.depth--
	}
}

// An apostrophe inside a bare word does not open a quoted token.
func (d *deepRecord) atToken() bool {
	return d.last == 0 || d.last == '{' || d.last == '[' || d.last == ',' || d.last == ':'
}

func (d *deepRecord) feedQuoted(c byte) {
	switch {
	case d.escape:
		d.escape = false
	case c == '\\':
		d.escape = true
	case c == d.quote:
		d.quote, d.last = 0, c
	}
}
