package redact

import "strings"

// pemLabelMax is the most bytes between the BEGIN or END keyword and the dashes
// that close the label, whitespace included; the closing dashes are not
// counted. A BEGIN label past it still opens a block. The bound equals the
// stream line bound, so a label that fits on a held line is always matched. The
// matcher keeps the label, so it holds at most this many bytes, plus the same
// number for the label of an open block, and does O(1) work per byte.
const (
	pemLabelMax = streamLineLimit
	pemDashMin  = 4
)

type pemPhase uint8

const (
	phDash    pemPhase = iota // counting the dashes before a keyword
	phLead                    // whitespace between the dashes and the keyword
	phKeyword                 // inside BEGIN or END
	phGap                     // after the keyword, before any whitespace
	phLabel                   // reading the label up to its closing dashes
)

// pemMatcher finds a private key BEGIN marker, or the END marker of a given
// label, one byte at a time. A marker is four or more dashes, optional
// whitespace, the keyword in any case, whitespace, a label and four or more dashes. The label is kept
// with ASCII letters lower-cased and each run of whitespace made one space, so
// two labels are the same label when their kept forms are equal. A BEGIN label
// must hold the words PRIVATE KEY. Text and stream code both use
// it, so they reach the same state however the input is cut.
type pemMatcher struct {
	end      bool
	anyEnd   bool
	want     string
	phase    pemPhase
	dashes   int
	word     int
	used     int
	gap      bool
	label    []byte
	pos      int
	runStart int
}

func newPEMMatcher(open bool, label string) pemMatcher {
	return pemMatcher{end: open, want: label}
}

func (m *pemMatcher) keyword() string {
	if m.end {
		return "end"
	}
	return "begin"
}

func isPEMSpace(c byte) bool { return c == ' ' || c == '\t' || c == '\v' || c == '\f' }

// step feeds one byte and reports a complete marker. The label of a BEGIN
// marker is in m.label until the next call.
func (m *pemMatcher) step(c byte) bool {
	m.pos++
	switch m.phase {
	case phDash:
		m.stepDash(c)
	case phLead:
		m.stepLead(c)
	case phKeyword:
		m.stepKeyword(c)
	case phGap:
		m.stepGap(c)
	default:
		return m.stepLabel(c)
	}
	return false
}

func (m *pemMatcher) restart(c byte) {
	m.phase, m.dashes = phDash, 0
	m.stepDash(c)
}

func (m *pemMatcher) stepDash(c byte) {
	switch {
	case c == '-':
		if m.dashes == 0 {
			m.runStart = m.pos - 1
		}
		m.dashes++
	case m.dashes >= pemDashMin && isPEMSpace(c):
		m.phase = phLead
	case m.dashes >= pemDashMin && lowerASCII(c) == m.keyword()[0]:
		m.phase, m.word = phKeyword, 1
	default:
		m.dashes = 0
	}
}

func (m *pemMatcher) stepLead(c byte) {
	switch {
	case isPEMSpace(c):
	case lowerASCII(c) == m.keyword()[0]:
		m.phase, m.word = phKeyword, 1
	default:
		m.restart(c)
	}
}

func (m *pemMatcher) stepKeyword(c byte) {
	word := m.keyword()
	if lowerASCII(c) != word[m.word] {
		m.restart(c)
		return
	}
	if m.word++; m.word == len(word) {
		m.phase = phGap
	}
}

func (m *pemMatcher) stepGap(c byte) {
	if !isPEMSpace(c) {
		m.restart(c)
		return
	}
	m.phase, m.used, m.gap, m.dashes = phLabel, 0, false, 0
	m.label = m.label[:0]
}

func (m *pemMatcher) stepLabel(c byte) bool {
	if c == '\n' || c == '\r' {
		m.restart(c)
		return false
	}
	if c == '-' {
		m.dashes++
		if m.dashes == pemDashMin {
			return m.labelDone()
		}
		return false
	}
	m.used += m.dashes + 1
	if m.used > pemLabelMax {
		return m.overflow(c)
	}
	for ; m.dashes > 0; m.dashes-- {
		m.add('-')
	}
	if isPEMSpace(c) {
		m.gap = len(m.label) > 0
	} else {
		m.add(lowerASCII(c))
	}
	return false
}

// overflow clears a BEGIN label that is too long to keep. An empty label
// cannot match an END, so the block remains open. An oversized END is not a
// marker.
func (m *pemMatcher) overflow(c byte) bool {
	if m.end {
		m.restart(c)
		return false
	}
	m.label = m.label[:0]
	m.phase, m.dashes = phDash, 0
	return true
}

func (m *pemMatcher) add(c byte) {
	if m.gap {
		m.label = append(m.label, ' ')
		m.gap = false
	}
	m.label = append(m.label, c)
}

// labelDone settles the label at its fourth closing dash.
func (m *pemMatcher) labelDone() bool {
	m.phase = phDash
	if m.accepts(m.label) {
		m.dashes = 0
		return true
	}
	m.dashes, m.runStart = pemDashMin, m.pos-pemDashMin
	return false
}

func (m *pemMatcher) accepts(label []byte) bool {
	if m.end {
		return len(label) > 0 && (m.anyEnd || string(label) == m.want)
	}
	return pemPrivateLabel(string(label))
}

// pemPrivateLabel reports a normalized label that names a private key: the
// words private key sit anywhere in it, so PGP PRIVATE KEY BLOCK and unknown
// labels such as FOO PRIVATE KEY are private and PUBLIC KEY is not.
func pemPrivateLabel(label string) bool {
	return strings.Contains(" "+label+" ", " private key ")
}

// pemRunEnd moves past the dashes that follow a marker's closing dashes. Four
// or more of them that lead into another marker are that marker's dashes and
// stay; any other run is part of the closing run.
func pemRunEnd(text string, end int) int {
	run := end
	for run < len(text) && text[run] == '-' {
		run++
	}
	if run-end >= pemDashMin && pemMarkerAt(text, run) {
		return end
	}
	return run
}

// pemMarkerAt reports a marker that starts at i, after dashes the caller has
// counted: a BEGIN marker of a private key, which includes one whose label is
// too long to keep, or an END marker of any label. It runs the matcher the
// block scanner runs, so the dashes a marker owns are the dashes the scanner
// takes for it. Prose such as end of file is text and keeps no dashes.
func pemMarkerAt(text string, i int) bool {
	return pemMarkerKindAt(text, i, true) || pemMarkerKindAt(text, i, false)
}

// pemBeginAt is pemMarkerAt for a BEGIN marker only.
func pemBeginAt(text string, i int) bool { return pemMarkerKindAt(text, i, false) }

func pemMarkerKindAt(text string, i int, isEnd bool) bool {
	m := pemMatcher{end: isEnd, anyEnd: isEnd, phase: phDash, dashes: pemDashMin}
	for j := i; j < len(text); j++ {
		if m.step(text[j]) {
			return true
		}
		if m.phase == phDash {
			return false
		}
	}
	return false
}

// pemFind runs m over text from from and returns the first marker: where its
// dashes start and where it ends, the whole closing dash run included.
func pemFind(text string, from int, m *pemMatcher) (start, end int, ok bool) {
	for i := from; i < len(text); i++ {
		if m.phase == phDash && m.dashes == 0 {
			k := strings.Index(text[i:], "----")
			if k < 0 {
				return 0, 0, false
			}
			i += k
			m.pos += k
		}
		if m.step(text[i]) {
			end = i + 1
			end = pemRunEnd(text, end)
			return from + m.runStart, end, true
		}
	}
	return 0, 0, false
}

// pemBegun is a private key BEGIN marker: where its dashes start, where the
// body starts and its normalized label.
type pemBegun struct {
	start, bodyStart int
	label            string
}

// pemBeginFrom finds the first private key BEGIN marker at or after from.
func pemBeginFrom(text string, from int) (pemBegun, bool) {
	m := newPEMMatcher(false, "")
	start, bodyStart, ok := pemFind(text, from, &m)
	if !ok {
		return pemBegun{}, false
	}
	return pemBegun{start, bodyStart, string(m.label)}, true
}

// pemEndFrom returns the offset after the first END marker at or after from
// whose label equals label. An END marker with another label is body.
func pemEndFrom(text string, from int, label string) (int, bool) {
	end, _, ok := pemEndOffsets(text, from, label)
	return end, ok
}

// The suffix offset can include trailing dashes that the matcher did not
// consume. They may belong to another marker after decoding escapes.
func pemEndOffsets(text string, from int, label string) (end, markerEnd int, ok bool) {
	m := newPEMMatcher(true, label)
	_, end, ok = pemFind(text, from, &m)
	return end, from + m.pos, ok
}

// pemBlock matches the first private key block at or after i, from its BEGIN
// marker to the end of its END marker, or to the end of the text when the
// block is not closed. The block is reported only when there is one.
func pemBlock(text string, i int) (matchSpan, bool) {
	begun, ok := pemBeginFrom(text, i)
	if !ok {
		return matchSpan{}, false
	}
	end, closed := pemEndFrom(text, begun.bodyStart, begun.label)
	if !closed {
		end = len(text)
	}
	return matchSpan{begun.start, end}, true
}

// pemOpenIn reports a private key BEGIN marker in text that no END marker of
// the same label closes, and its label. A BEGIN inside a block is body.
func pemOpenIn(text string) (string, bool) {
	for from := 0; ; {
		begun, ok := pemBeginFrom(text, from)
		if !ok {
			return "", false
		}
		end, closed := pemEndFrom(text, begun.bodyStart, begun.label)
		if !closed {
			return begun.label, true
		}
		from = end
	}
}

// pemRoll follows a block on a line that cannot be held for pemOpenIn.
type pemRoll struct {
	m      pemMatcher
	label  string
	offset int
	end    int
	open   bool
	closed bool
}

func (r *pemRoll) feed(piece string) {
	for i := 0; i < len(piece); i++ {
		if r.m.phase == phDash && r.m.dashes == 0 {
			next := strings.IndexByte(piece[i:], '-')
			if next < 0 {
				r.offset += len(piece) - i
				return
			}
			i += next
			r.offset += next
		}
		r.writeByte(piece[i])
	}
}

func (r *pemRoll) writeByte(c byte) {
	r.offset++
	if r.m.step(c) {
		r.advance()
	}
}

func (r *pemRoll) finishLabel() {
	m := &r.m
	// A short dash run left at the line boundary cannot close the label.
	if m.phase == phLabel && m.used+m.dashes > pemLabelMax && m.overflow(0) {
		r.advance()
	}
}

func (r *pemRoll) advance() {
	if r.open {
		if !r.closed {
			r.end = r.offset
		}
		r.open, r.closed, r.label = false, true, ""
	} else {
		r.open, r.label = true, string(r.m.label)
	}
	r.m = newPEMMatcher(r.open, r.label)
}
