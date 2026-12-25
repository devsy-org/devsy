package redact

import (
	"unicode/utf16"
	"unicode/utf8"
)

type pemJSONPhase uint8

const (
	pemJSONStart pemJSONPhase = iota
	pemJSONGroup
	pemJSONString
	pemJSONDone
	pemJSONDeep
	pemJSONRejected
)

// Wait for a complete JSON line before trusting a decoded END. A malformed
// quoted fragment must not close a block.
type pemJSONRoll struct {
	scanner jsonScanner
	phase   pemJSONPhase
	roll    pemRoll
	opener  pemRoll
	unit    rune
	high    rune
	offset  int
	rawEnd  int
	opened  int
	escaped bool
	wasOpen bool
}

func newPEMJSONRoll(roll pemRoll) pemJSONRoll {
	return pemJSONRoll{roll: roll, wasOpen: roll.open}
}

func (j *pemJSONRoll) feed(text string, rawEnd int) {
	j.rawEnd = rawEnd
	for i := range len(text) {
		j.offset++
		j.step(text[i])
		if j.phase == pemJSONRejected {
			return
		}
	}
}

func (j *pemJSONRoll) step(c byte) {
	switch j.phase {
	case pemJSONStart:
		j.start(c)
	case pemJSONGroup, pemJSONString:
		j.read(c)
	case pemJSONDone:
		if !isJSONSpace(c) {
			j.phase = pemJSONRejected
		}
	case pemJSONDeep:
		j.readDeep(c)
	case pemJSONRejected:
	}
}

func (j *pemJSONRoll) start(c byte) {
	switch {
	case isJSONSpace(c):
	case c == '"':
		j.phase = pemJSONString
		j.scanner.beginString(false)
	case c == '{' || c == '[':
		j.phase = pemJSONGroup
		j.scanner.feed(c)
	default:
		j.phase = pemJSONRejected
	}
}

func (j *pemJSONRoll) read(c byte) {
	inString, escape, hex := j.scanner.state == scanString, j.scanner.escape, j.scanner.hex
	switch j.scanner.feed(c) {
	case statusInvalid:
		j.reject()
	case statusDone:
		j.phase = pemJSONDone
	case statusIdle, statusOpen:
		if inString {
			j.readString(c, escape, hex)
		}
	}
}

func (j *pemJSONRoll) reject() {
	switch {
	case j.phase == pemJSONDeep:
		j.scanner.reset()
		j.high, j.roll.m = 0, newPEMMatcher(false, "")
	case j.scanner.tooDeep:
		j.phase = pemJSONDeep
		j.scanner.reset()
		if j.wasOpen && !j.afterRawEnd(j.opened) {
			j.roll = j.opener
		}
		j.opener = pemRoll{}
	default:
		j.phase = pemJSONRejected
	}
}

// Beyond the grammar's depth limit, only look for a possible BEGIN. A
// quoted string found without validating the document cannot authorize END.
func (j *pemJSONRoll) readDeep(c byte) {
	if j.roll.open {
		return
	}
	if j.scanner.state == scanString {
		j.read(c)
	} else if c == '"' {
		j.scanner.beginString(false)
	}
}

func (j *pemJSONRoll) readString(c byte, escape bool, hex uint8) {
	switch {
	case j.scanner.state != scanString:
		j.finishString()
	case hex != 0:
		j.unit = j.unit<<4 | hexValue(c)
		if hex == 1 {
			j.writeRune(j.unit)
		}
	case escape:
		j.escaped = true
		j.unit = 0
		if c != 'u' {
			j.writeRune(rune(simpleEscapeByte(c)))
		}
	case c != '\\':
		j.flushHigh()
		j.writeByte(c)
	}
}

func (j *pemJSONRoll) finishString() {
	j.flushHigh()
	if j.phase != pemJSONDeep {
		wasOpen := j.roll.open
		j.roll.finishLabel()
		j.noteOpening(wasOpen)
	}
	j.roll.m = newPEMMatcher(j.roll.open, j.roll.label)
	j.opener.m = pemMatcher{}
	if j.phase == pemJSONString {
		j.phase = pemJSONDone
	}
}

func (j *pemJSONRoll) writeRune(r rune) {
	if j.high != 0 && r >= 0xdc00 && r <= 0xdfff {
		r = utf16.DecodeRune(j.high, r)
		j.high = 0
	}
	j.flushHigh()
	if r >= 0xd800 && r <= 0xdbff {
		j.high = r
		return
	}
	j.writeRuneBytes(r)
}

func (j *pemJSONRoll) writeRuneBytes(r rune) {
	var b [utf8.UTFMax]byte
	for _, c := range utf8.AppendRune(b[:0], r) {
		j.writeByte(c)
	}
}

func (j *pemJSONRoll) writeByte(c byte) {
	if j.phase == pemJSONDeep && j.wasOpen && !j.afterRawEnd(j.offset) {
		return
	}
	j.rememberFallbackBegin(c)
	wasOpen := j.roll.open
	j.roll.writeByte(c)
	j.noteOpening(wasOpen)
}

func (j *pemJSONRoll) noteOpening(wasOpen bool) {
	if !wasOpen && j.roll.open {
		j.opened = j.offset
	}
}

// Keep an opener the validated matcher may read as body after a raw END.
// Only depth fallback uses it, and it never authorizes a close.
func (j *pemJSONRoll) rememberFallbackBegin(c byte) {
	if j.phase != pemJSONDeep && j.wasOpen && j.afterRawEnd(j.offset) && !j.opener.open {
		j.opener.writeByte(c)
	}
}

func (j *pemJSONRoll) afterRawEnd(offset int) bool {
	return j.rawEnd > 0 && offset > j.rawEnd
}

func (j *pemJSONRoll) flushHigh() {
	if j.high == 0 {
		return
	}
	j.high = 0
	j.writeRuneBytes(utf8.RuneError)
}

func (j *pemJSONRoll) preferred(raw pemRoll) *pemRoll {
	if !j.escaped {
		return nil
	}
	if j.phase == pemJSONDeep {
		return j.preferDeep(raw)
	}
	if j.phase == pemJSONDone && j.needsDecodedRecord(raw) {
		return &j.roll
	}
	return nil
}

func (j *pemJSONRoll) preferDeep(raw pemRoll) *pemRoll {
	if !j.roll.open || (j.wasOpen && !raw.closed) {
		return nil
	}
	if raw.open && j.roll.label != raw.label {
		j.roll.label = ""
	}
	j.roll.closed = raw.closed
	return &j.roll
}

func (j *pemJSONRoll) needsDecodedRecord(raw pemRoll) bool {
	// Equal states do not show that the END offset is the same in the source.
	return j.roll.closed || raw.closed || j.roll.open != raw.open || j.roll.label != raw.label
}
