package diagnosticredact

import "strings"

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
	if !m.structured(input) {
		return
	}
	n, complete := m.structuredRecord(input)
	if n == 0 {
		return
	}
	frame := candidateFrame{start: pos - c.start, end: pos - c.start + n, complete: complete}
	end := c.start + m.writeCandidate(value[c.start:], frame)
	c.start, c.scan = end, end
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
		m.output.WriteString(wholeRecord(m.redactor, text[frame.start:frame.end]))
	} else {
		m.output.WriteString(m.redactor.Mask())
	}
	return frame.end
}

func (m *recordMasker) overlappingField(text string, at int) (int, bool) {
	if !strings.ContainsAny(text[:at], ":=") {
		return 0, false
	}
	for _, edit := range m.redactor.DiagnosticFieldEdits(text) {
		if edit.Start > at {
			break
		}
		if edit.End > at {
			return edit.Start, true
		}
	}
	return 0, false
}

func (m *recordMasker) fieldTailEnd(text string, frame candidateFrame) int {
	if m.scanBudget < int64(len(text)) {
		return len(text)
	}
	m.scanBudget -= int64(len(text))
	for _, edit := range m.redactor.DiagnosticFieldEdits(text) {
		if edit.Start > frame.start {
			break
		}
		if edit.End > frame.start {
			return max(frame.end, edit.End)
		}
	}
	return len(text)
}

func (m *recordMasker) writeFields(text string) {
	if !strings.ContainsAny(text, ":=") {
		m.output.WriteString(text)
		return
	}
	from := 0
	for _, edit := range m.redactor.DiagnosticFieldEdits(text) {
		m.output.WriteString(text[from:edit.Start])
		m.output.WriteString(edit.Replacement)
		from = edit.End
	}
	m.output.WriteString(text[from:])
}
