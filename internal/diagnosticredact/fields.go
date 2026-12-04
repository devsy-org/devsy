package diagnosticredact

import (
	"strings"

	"github.com/devsy-org/devsy/logging/redact"
)

func (m *recordMasker) writeFields(text string) {
	if !strings.ContainsAny(text, ":=") {
		m.output.WriteString(text)
		return
	}
	for text != "" {
		size := m.fieldChunkSize(text)
		m.writeFieldChunk(text[:size])
		text = text[size:]
	}
}

func (m *recordMasker) writeFieldChunk(text string) {
	from := 0
	for _, edit := range m.fieldEdits(text) {
		m.output.WriteString(text[from:edit.Start])
		m.output.WriteString(edit.Replacement)
		from = edit.End
	}
	m.output.WriteString(text[from:])
}

func (m *recordMasker) fieldEdits(text string) []redact.DiagnosticFieldEdit {
	if !strings.ContainsAny(text, ":=") {
		return nil
	}
	if len(text) <= maxStructuredRecordBytes {
		return m.redactor.DiagnosticFieldEdits(text)
	}
	end := len(strings.TrimSuffix(strings.TrimSuffix(text, "\n"), "\r"))
	return []redact.DiagnosticFieldEdit{{End: end, Replacement: m.redactor.Mask()}}
}

func (m *recordMasker) overlappingField(text string, at int) (int, bool) {
	if !strings.ContainsAny(text[:at], ":=") {
		return 0, false
	}
	edit, ok := m.fieldCovering(text, at)
	return edit.Start, ok
}

func (m *recordMasker) fieldCovering(text string, at int) (redact.DiagnosticFieldEdit, bool) {
	start, chunk := m.fieldChunkAt(text, at)
	for _, edit := range m.fieldEdits(chunk) {
		edit.Start += start
		edit.End += start
		if edit.Start > at {
			break
		}
		if edit.End > at {
			return edit, true
		}
	}
	return redact.DiagnosticFieldEdit{}, false
}

func (m *recordMasker) fieldChunkAt(text string, at int) (int, string) {
	for start := 0; start < len(text); {
		size := m.fieldChunkSize(text[start:])
		end := start + size
		if at < end {
			return start, text[start:end]
		}
		start = end
	}
	return len(text), ""
}

func (m *recordMasker) fieldChunkSize(text string) int {
	if len(text) <= maxStructuredRecordBytes {
		return len(text)
	}
	for before := maxStructuredRecordBytes; before > 0; {
		line := strings.LastIndexAny(text[:before], "\r\n")
		if line < 0 {
			break
		}
		end := afterLineBreak(text, line)
		if m.startsIndependentField(text[end:]) {
			return end
		}
		before = line
	}
	return m.nextFieldBoundary(text)
}

func (m *recordMasker) nextFieldBoundary(text string) int {
	for end := maxStructuredRecordBytes; end < len(text); {
		line := strings.IndexAny(text[end:], "\r\n")
		if line < 0 {
			break
		}
		end = afterLineBreak(text, end+line)
		if m.startsIndependentField(text[end:]) {
			return end
		}
	}
	return len(text)
}

func afterLineBreak(text string, at int) int {
	if strings.HasPrefix(text[at:], "\r\n") {
		return at + 2
	}
	return at + 1
}

func (m *recordMasker) startsIndependentField(text string) bool {
	if text == "" {
		return true
	}
	if text[0] == ' ' || text[0] == '\t' {
		return false
	}
	// Ask the shared scanner whether this line starts an unindented scheme fold.
	const label = "Authorization:\n"
	const schemePrefixBytes = 8
	probe := label + text[:min(len(text), schemePrefixBytes)]
	for _, edit := range m.redactor.DiagnosticFieldEdits(probe) {
		if edit.Start < len(label) {
			return false
		}
	}
	return true
}
