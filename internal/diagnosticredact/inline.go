package diagnosticredact

import (
	"encoding/json"
	"strings"
)

type recordCursor struct {
	start, scan int
	lineStart   bool
}

type candidateFrame struct {
	start, end int
	complete   bool
}

func (m *recordMasker) maskTextAndRecords(value string) {
	cursor := recordCursor{lineStart: true}
	for cursor.scan < len(value) {
		pos := cursor.scan
		input := value[pos:]
		switch input[0] {
		case '\r', '\n':
			cursor.nextLine(input)
		case '[', '{', '"':
			m.maskCandidate(value, &cursor)
		case ' ', '\t':
			cursor.scan++
		default:
			cursor.scan += nextCandidate(input)
			cursor.lineStart = false
		}
	}
	m.writeFields(value[cursor.start:])
}

func nextCandidate(text string) int {
	next := strings.IndexAny(text, "\r\n[{\"")
	if next < 0 {
		return len(text)
	}
	return next
}

func (c *recordCursor) nextLine(text string) {
	c.scan++
	if strings.HasPrefix(text, "\r\n") {
		c.scan++
	}
	c.lineStart = true
}

func (m *recordMasker) maskCandidate(value string, c *recordCursor) {
	pos := c.scan
	c.scan++
	input := value[pos:]
	atLineStart := c.lineStart
	c.lineStart = false
	if input[0] == '"' && !atLineStart {
		return
	}
	if skip := m.unstructuredObjectRun(input); skip != 0 {
		c.scan = pos + skip
		return
	}
	n, complete := m.parseCandidate(input)
	if m.parseBudget == 0 {
		m.writeFields(value[c.start:pos])
		m.output.WriteString(m.redactor.Mask())
		c.start, c.scan = len(value), len(value)
		return
	}
	if n == 0 {
		return
	}
	frame := candidateFrame{start: pos - c.start, end: pos - c.start + n, complete: complete}
	end := c.start + m.writeCandidate(value[c.start:], frame)
	c.start, c.scan = end, end
	c.lineStart = true
}

func (m *recordMasker) unstructuredObjectRun(text string) int {
	if !strings.HasPrefix(text, "{{") || strings.HasPrefix(m.redactor.Mask(), "{") {
		return 0
	}
	// Only the last brace can open an object or a masked scalar.
	return len(text) - len(strings.TrimLeft(text, "{")) - 1
}

func (m *recordMasker) parseCandidate(input string) (int, bool) {
	if !m.structured(input) || m.parseBudget == 0 {
		return 0, false
	}
	n, complete := m.structuredRecord(input)
	if complete {
		// A complete record is decoded again by the shared sanitizer.
		m.parseBudget = max(0, m.parseBudget-n)
	}
	return n, complete
}

func quotedMember(text string) bool {
	text = strings.TrimLeft(text, " \t")
	return text != "" && (text[0] == ':' || text[0] == '=')
}

func (m *recordMasker) writeCandidate(text string, frame candidateFrame) int {
	if edit, ok := m.overlappingField(text[:frame.end], frame.start); ok {
		end := m.fieldTailEnd(text, frame)
		m.writeFields(text[:edit])
		m.output.WriteString(m.redactor.Mask())
		return end
	}
	m.writeFields(text[:frame.start])
	if frame.complete {
		m.writeCompleteCandidate(text[frame.start:frame.end])
	} else {
		m.output.WriteString(m.redactor.Mask())
	}
	return frame.end
}

func (m *recordMasker) writeCompleteCandidate(text string) {
	masked := wholeRecord(m.redactor, text)
	if text[0] == '"' && masked != text {
		// A decoded label in a masked scalar must not frame the following text.
		scalar, _ := json.Marshal(m.redactor.Mask())
		m.output.Write(scalar)
		return
	}
	m.output.WriteString(masked)
}

func (m *recordMasker) fieldTailEnd(text string, frame candidateFrame) int {
	if m.scanBudget < int64(len(text)) {
		return len(text)
	}
	m.scanBudget -= int64(len(text))
	if edit, ok := m.fieldCovering(text, frame.start); ok {
		return max(frame.end, edit.End)
	}
	return len(text)
}
