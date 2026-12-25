package redact

// memberOutKeep is the largest output buffer kept between writes; a bigger
// one came from a big chunk and is released rather than held.
const memberOutKeep = 64 * 1024

const (
	maxMemberKey = 64
	// memberEscapedKeyMax bounds a key that holds an escape, whose raw form can
	// be six bytes for each decoded one.
	memberEscapedKeyMax = 6 * maxMemberKey
	memberHeldCap       = 2*memberEscapedKeyMax + 2
)

const (
	memberText          = iota // outside any member
	memberKey                  // after an opening quote
	memberAfterKey             // after the closing quote, before ':'
	memberBeforeValue          // after ':'
	memberValue                // swallowing a sensitive value
	memberLongSeparator        // a key whose blank run before ':' outgrew the held bytes
	memberPublicString         // copying a string value of a key that is not a credential
)

// memberContainers is the kind of each open bracket seen in text, one bit per
// level, set for an object. Levels past its size read as arrays.
type memberContainers struct {
	bits  [4]uint64
	depth int
}

func (m *memberContainers) push(object bool) {
	if m.depth < len(m.bits)*64 {
		bit := uint64(1) << (m.depth % 64)
		if object {
			m.bits[m.depth/64] |= bit
		} else {
			m.bits[m.depth/64] &^= bit
		}
	}
	m.depth++
}

func (m *memberContainers) pop() {
	if m.depth > 0 {
		m.depth--
	}
}

func (m *memberContainers) inObject() bool {
	top := m.depth - 1
	return top >= 0 && top < len(m.bits)*64 && m.bits[top/64]&(1<<(top%64)) != 0
}

// track follows brackets in text outside strings.
func (m *memberContainers) track(c byte) {
	switch c {
	case '{':
		m.push(true)
	case '[':
		m.push(false)
	case '}', ']':
		m.pop()
	}
}

// memberMasker replaces the value of every quoted key whose name holds a
// credential word, keeping the key and the punctuation. It reads bytes, so a
// member is found after any prefix, alone on a line, in pretty JSON or in a
// single-quoted dict, and the result does not depend on chunk edges. It holds
// only a key candidate, never a line. A chunkStream runs it before the record
// rules, on the bytes as they came in, so a record rule cannot hide a key from
// it; a value it shortens is shorter for the record rules and the record limit
// too. mask is the JSON-encoded mask, quotes included.
//
// Known limits: a quote is read by where it sits, so a single-quoted string
// longer than the held bytes loses its end and a prose apostrophe cannot be
// told from a quote with certainty; members inside backslash-escaped JSON
// that is not a key's own value are not masked; and a mask put inside a
// string value is not escaped for that string.
type memberMasker struct {
	mask    string
	out     []byte
	held    [memberHeldCap]byte
	heldLen int
	keyEnd  int
	state   int
	quote   byte
	depth   int
	esc     bool
	// keyEsc is set after a backslash in a key, so the next byte is escaped.
	keyEsc bool
	// keyEscaped is set when the key holds a backslash.
	keyEscaped bool
	sensitive  bool
	// prev is the last byte of text outside strings that was not a blank, and
	// ctxOpen tells that the candidate being held opened where a JSON string
	// starts: after '[', ',' or '{', or at the start of the input.
	prev    byte
	ctxOpen bool
	// longKey marks a closed run whose decoded name is too long to be a key
	// name; it is kept as a key with a public value.
	longKey bool
	// outer is the quote of a JSON string too long to hold. It is scanned for
	// members as text but ends at its own closing quote, whatever started inside.
	outer    byte
	outerEsc bool
	// outerContainers is the bracket state where the over-long string started;
	// brackets inside the string do not change it.
	outerContainers memberContainers
	// containers tracks the open brackets seen in text, and keyPos tells that
	// the candidate being held opened where an object key starts.
	containers memberContainers
	keyPos     bool
}

// afterValue stands for the end of a string or a value in prev.
const afterValue = 'v'

func (w *memberMasker) write(text string) string {
	w.out = w.out[:0]
	for i := range len(text) {
		w.step(text[i])
	}
	result := string(w.out)
	if cap(w.out) > memberOutKeep {
		w.out = nil
	}
	return result
}

// flush gives up the key candidate that was still pending, reading its bytes
// again as text, since a later quote inside it may start a real member.
func (w *memberMasker) flush() string {
	w.out = w.out[:0]
	w.drain()
	w.outer, w.outerEsc = 0, false
	result := string(w.out)
	w.out = w.out[:0]
	return result
}

// drain reads a pending key candidate again as text until none is left, and
// ends any member the candidate started.
func (w *memberMasker) drain() {
	for w.heldLen > 0 {
		w.release()
	}
	w.state = memberText
}

func (w *memberMasker) step(c byte) {
	if w.outer == 0 {
		w.dispatch(c)
		return
	}
	if w.endsOuter(c) {
		return
	}
	if w.outer != 0 {
		w.dispatch(c)
		return
	}
	// A line break ended the string. Its pending inner text, closed or not,
	// is read again first, so the brackets in it are dropped with the rest of
	// the string.
	saved := w.outerContainers
	w.drain()
	w.outerContainers, w.containers = saved, saved
	w.step(c)
}

// endsOuter follows the escapes of an over-long JSON string and ends it at its
// closing quote, closing every key candidate that started inside.
func (w *memberMasker) endsOuter(c byte) bool {
	switch {
	case isLineBreakByte(c):
		w.outer, w.outerEsc = 0, false
	case w.outerEsc:
		w.outerEsc = false
	case c == '\\':
		w.outerEsc = true
	case c == w.outer:
		w.outer = 0
		w.drain()
		w.containers = w.outerContainers
		w.out = append(w.out, c)
		w.prev = afterValue
		return true
	}
	return false
}

// enterOuter gives up a held key that grew too long and reads it again as the
// start of a string whose end is still ahead.
func (w *memberMasker) enterOuter(c byte) {
	var rest [memberHeldCap]byte
	n := copy(rest[:], w.held[1:w.heldLen])
	w.out = append(w.out, w.held[0])
	w.heldLen, w.state = 0, memberText
	w.outer, w.outerEsc = w.held[0], false
	w.outerContainers = w.containers
	for _, b := range rest[:n] {
		w.step(b)
	}
	w.step(c)
}

func (w *memberMasker) dispatch(c byte) {
	switch w.state {
	case memberText:
		w.text(c)
	case memberKey:
		w.key(c)
	case memberAfterKey:
		w.afterKey(c)
	case memberBeforeValue:
		w.beforeValue(c)
	case memberLongSeparator:
		w.longSeparator(c)
	case memberPublicString:
		w.publicString(c)
	default:
		w.value(c)
	}
}

func (w *memberMasker) text(c byte) {
	if c == '"' || c == '\'' {
		w.held[0], w.heldLen, w.state, w.quote = c, 1, memberKey, c
		w.keyEsc, w.keyEscaped = false, false
		w.ctxOpen = w.prev == 0 || w.prev == '[' || w.prev == ',' || w.prev == '{'
		w.keyPos = w.ctxOpen && w.containers.inObject()
		w.longKey = false
		return
	}
	w.out = append(w.out, c)
	w.containers.track(c)
	if !isMemberSpace(c) {
		w.prev = c
	}
}

func (w *memberMasker) hold(c byte) {
	w.held[w.heldLen] = c
	w.heldLen++
}

func (w *memberMasker) key(c byte) {
	switch {
	case isLineBreakByte(c):
		w.abandon(c)
	case w.keyEsc:
		w.keyEsc = false
		w.hold(c)
	case c == w.quote:
		w.closeKey(c)
	case w.heldLen > w.keyLimit():
		w.abandonLong(c)
	default:
		w.keyEsc = c == '\\'
		w.keyEscaped = w.keyEscaped || w.keyEsc
		w.hold(c)
	}
}

// abandonLong gives up a key that outgrew the held bytes. A double quote that
// opens where a JSON string starts is the start of a string with an end ahead.
func (w *memberMasker) abandonLong(c byte) {
	if w.ctxOpen && w.quote == '"' {
		w.enterOuter(c)
		return
	}
	w.abandon(c)
}

func (w *memberMasker) keyLimit() int {
	if w.keyEscaped {
		return memberEscapedKeyMax
	}
	return maxMemberKey
}

// closeKey ends a key at its quote. A decoded name as long as a key the
// masker gives up on is given up on too, so an escape cannot lengthen a key.
func (w *memberMasker) closeKey(c byte) {
	if len(decodeMemberName(string(w.held[1:w.heldLen]))) > maxMemberKey {
		if !w.ctxOpen {
			w.abandon(c)
			return
		}
		w.longKey = true
	}
	w.keyEnd = w.heldLen
	w.hold(c)
	w.state = memberAfterKey
}

func (w *memberMasker) afterKey(c byte) {
	switch {
	case c == ':':
		w.sensitive = w.keyIsSensitive()
		w.out = append(append(w.out, w.held[:w.heldLen]...), c)
		w.heldLen, w.state = 0, memberBeforeValue
	case isMemberSpace(c) && w.heldLen < memberHeldCap:
		w.hold(c)
	case isMemberSpace(c):
		w.commitKey(c)
	default:
		w.endRun(c)
	}
}

// keyIsSensitive reports a held key whose name holds a credential word. A key
// too long to be one is a public key, as the masker gives up on such keys.
func (w *memberMasker) keyIsSensitive() bool {
	return !w.longKey && memberCredentialName(decodeMemberName(string(w.held[1:w.keyEnd])))
}

// endRun reads c after a closed run that is not a key. Where a JSON string
// starts and a delimiter follows, the run was a string and ends at its quote.
// Anything else leaves it unknown, so its bytes are read again as text.
func (w *memberMasker) endRun(c byte) {
	if w.ctxOpen && isMemberEnd(c) {
		w.releaseString()
		w.dispatch(c)
		return
	}
	w.abandon(c)
}

// commitKey ends the hold on a key whose blank run before ':' filled the held
// bytes. The key keeps its class: a sensitive one still masks the value after
// the colon, however long the run is, and a public one still has its string
// value copied whole.
func (w *memberMasker) commitKey(c byte) {
	if w.longKey {
		w.commitLongKey(c)
		return
	}
	w.sensitive = w.keyIsSensitive()
	w.out = append(w.out, w.held[:w.heldLen]...)
	w.heldLen, w.state = 0, memberLongSeparator
	w.dispatch(c)
}

// commitLongKey ends the hold on a closed run too long to be a key whose
// blanks filled the held bytes. Where an object key starts it is passed on as
// it is. Elsewhere it may be a string in an array, so its inside is read again
// first. A colon after the blanks still makes it a public key.
func (w *memberMasker) commitLongKey(c byte) {
	if w.keyPos {
		w.out = append(w.out, w.held[:w.heldLen]...)
		w.heldLen = 0
	} else {
		w.releaseString()
	}
	w.sensitive, w.state = false, memberLongSeparator
	w.dispatch(c)
}

func (w *memberMasker) longSeparator(c byte) {
	switch {
	case isMemberSpace(c):
		w.out = append(w.out, c)
	case c == ':':
		w.out = append(w.out, c)
		w.state = memberBeforeValue
	default:
		w.state = memberText
		w.dispatch(c)
	}
}

// abandon gives up a key candidate and reads c after it.
func (w *memberMasker) abandon(c byte) {
	w.release()
	w.dispatch(c)
}

// release gives up a key candidate: its opening quote is plain text and the
// rest is read again, since a later quote may open a real key.
func (w *memberMasker) release() {
	var rest [memberHeldCap]byte
	n := copy(rest[:], w.held[1:w.heldLen])
	w.out = append(w.out, w.held[0])
	w.heldLen, w.state = 0, memberText
	for _, b := range rest[:n] {
		w.dispatch(b)
	}
}

// releaseString gives up a quoted run that closed but is not followed by a
// colon. Its inside is read again, since it may hold a member, but nothing
// that starts there may reach past the closing quote: the quote ends the
// string, so a quote inside it never pairs with one after it.
func (w *memberMasker) releaseString() {
	var held [memberHeldCap]byte
	n := copy(held[:], w.held[:w.heldLen])
	keyEnd := w.keyEnd
	outer, outerEsc, containers, outerContainers := w.outer, w.outerEsc, w.containers, w.outerContainers
	w.heldLen, w.state = 0, memberText
	w.out = append(w.out, held[0])
	for _, b := range held[1:keyEnd] {
		w.dispatch(b)
	}
	w.drain()
	w.outer, w.outerEsc, w.containers, w.outerContainers = outer, outerEsc, containers, outerContainers
	w.out = append(w.out, held[keyEnd:n]...)
	w.prev = afterValue
}

func (w *memberMasker) beforeValue(c byte) {
	switch {
	case isMemberSpace(c):
		w.out = append(w.out, c)
	case !w.sensitive && (c == '"' || c == '\''):
		w.out = append(w.out, c)
		w.quote, w.esc, w.state = c, false, memberPublicString
	case !w.sensitive || isMemberEnd(c):
		w.state = memberText
		w.dispatch(c)
	default:
		w.begin(c)
	}
}

// publicString copies the string value of a key that is not a credential, so
// a quote inside it is never read as the start of a key. Like any string value
// it ends at its closing quote or at the end of the line.
func (w *memberMasker) publicString(c byte) {
	switch {
	case isLineBreakByte(c):
		w.state = memberText
		w.dispatch(c)
	case w.esc:
		w.esc = false
		w.out = append(w.out, c)
	default:
		w.esc = c == '\\'
		w.out = append(w.out, c)
		if c == w.quote {
			w.state, w.prev = memberText, afterValue
		}
	}
}

func isMemberSpace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r'
}

func isMemberEnd(c byte) bool {
	return c == ',' || c == '}' || c == ']'
}

func (w *memberMasker) begin(c byte) {
	w.depth, w.quote, w.esc, w.state = 0, 0, false, memberValue
	switch c {
	case '"', '\'':
		w.quote = c
	case '{', '[':
		w.depth = 1
	}
	w.out = append(w.out, w.mask...)
}

func (w *memberMasker) value(c byte) {
	if w.endsBare(c) || w.endsString(c) {
		w.esc, w.state = false, memberText
		w.dispatch(c)
		return
	}
	switch {
	case w.esc:
		w.esc = false
	case w.quote != 0:
		w.inString(c)
	default:
		w.nest(c)
	}
}

// endsBare reports the end of an unquoted, unnested value.
func (w *memberMasker) endsBare(c byte) bool {
	return w.depth == 0 && w.quote == 0 && (isMemberEnd(c) || c == '\n' || c == '\r')
}

// endsString reports the end of the line inside a top-level string value, which
// cannot hold a raw line break, even after a backslash.
func (w *memberMasker) endsString(c byte) bool {
	return w.depth == 0 && w.quote != 0 && isLineBreakByte(c)
}

// nest tracks quotes and brackets of a value outside any string.
func (w *memberMasker) nest(c byte) {
	switch c {
	case '"', '\'':
		w.quote = c
	case '{', '[':
		w.depth++
	case '}', ']':
		if w.depth--; w.depth <= 0 {
			w.state, w.prev = memberText, afterValue
		}
	}
}

// inString ends a string at its closing quote.
func (w *memberMasker) inString(c byte) {
	switch c {
	case '\\':
		w.esc = true
	case w.quote:
		w.quote = 0
		if w.depth == 0 {
			w.state, w.prev = memberText, afterValue
		}
	}
}

// memberCredentialName applies the shared credential-word rules, so a JSON
// member is masked exactly when the same key would be masked elsewhere.
func memberCredentialName(name string) bool {
	return credentialKey(name)
}
