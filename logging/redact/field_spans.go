package redact

import "strings"

type fieldSpan struct {
	label, start, end int
	quoteWidth        int
}

// An exact member can close off an exact header; an expanded-only member
// cannot. Keep the two framing horizons in the same delimiter walk.
type fieldFrame struct {
	rawMemberEnd int
	member       coveredRun
	headerEnd    int
	last         fieldSpan
	schemeLabel  int
}

type fieldScan struct {
	text, mask string
	folded     bool
	emit       func(int, int)
}

func (r *Redactor) scanFieldSpans(text string, emit func(int, int)) authorizationFold {
	scan := fieldScan{text: text, mask: r.Mask(), folded: r != nil && r.foldedHeaders, emit: emit}
	expanded := fieldFrame{schemeLabel: -1}
	exact := fieldFrame{schemeLabel: -1}
	for from := 0; from < len(text); {
		delimiter := strings.IndexAny(text[from:], ":=")
		if delimiter < 0 {
			break
		}
		at := from + delimiter
		label := credentialBefore(text, at)
		from = at + 1
		if label.start < 0 && label.exact < 0 {
			continue
		}
		span := scan.span(label, skipFieldSpace(text, from))
		expandedStart := scan.frame(&expanded, span, false)
		span.label = label.exact
		exactStart := scan.frame(&exact, span, true)
		scan.emitUnion(expandedStart, exactStart)
		from = scan.resume(from, max(expandedStart.end, exactStart.end))
	}
	if emit != nil {
		return noAuthorizationFold
	}
	return max(expanded.foldAtEnd(text, false), exact.foldAtEnd(text, true))
}

func (s fieldScan) resume(from, end int) int {
	if !s.folded && end > from && atLineEnd(s.text, end) {
		return end
	}
	return from
}

func (s fieldScan) span(label fieldLabel, start int) fieldSpan {
	end := start
	if label.quoteWidth != 0 {
		end = quotedEnd(s.text, start)
	}
	return fieldSpan{label: label.start, start: start, end: end, quoteWidth: label.quoteWidth}
}

func (s fieldScan) emitUnion(a, b fieldSpan) {
	if s.emit == nil {
		return
	}
	if b.end > b.start && (a.end <= a.start || b.start < a.start) {
		a, b = b, a
	}
	s.emit(a.start, a.end)
	s.emit(b.start, b.end)
}

func (s fieldScan) frame(state *fieldFrame, span fieldSpan, exact bool) fieldSpan {
	if span.label < 0 || !s.frameValue(state, &span) {
		return fieldSpan{}
	}
	if !s.folded {
		return span
	}
	if span.label < state.last.end {
		if span.end <= state.last.end {
			return fieldSpan{}
		}
		state.last.end = span.end
	} else {
		state.last = span
	}
	s.extendEmptyFold(&state.last, exact)
	return state.last
}

func (s fieldScan) frameValue(state *fieldFrame, span *fieldSpan) bool {
	if span.quoteWidth != 0 {
		return s.frameMember(state, span)
	}
	if span.label < max(state.member.end, state.headerEnd) {
		return false
	}
	if s.folded {
		span.end += memberFoldTail.FindStringIndex(s.text[span.start:])[1]
	} else {
		span.end = lineEnd(s.text, span.start)
	}
	state.headerEnd = span.end
	return true
}

func (s fieldScan) frameMember(state *fieldFrame, span *fieldSpan) bool {
	if span.label < state.rawMemberEnd {
		return false
	}
	state.rawMemberEnd = span.end
	if s.emit == nil && coveredFold(s.text, span) == foldScheme {
		state.schemeLabel = span.label
	}
	if span.label < state.member.end {
		if !s.folded || state.member.reach(s.text, s.mask, span) <= state.member.end {
			return false
		}
	} else if !memberToMask(s.text, s.mask, span, s.folded) {
		return false
	}
	state.member.set(span.end)
	return true
}

func (s fieldScan) extendEmptyFold(span *fieldSpan, exact bool) {
	for endsWithEmptyField(s.text[span.label:span.end], exact) {
		tail := foldTailPattern.FindStringIndex(s.text[span.end:])
		if tail == nil {
			break
		}
		span.end += tail[1]
	}
}

func endsWithEmptyField(text string, exact bool) bool {
	text = text[strings.LastIndexAny(text, "\r\n")+1:]
	at := strings.LastIndexAny(text, ":=")
	if at < 0 {
		return false
	}
	label := credentialBefore(text, at)
	start := label.start
	if exact {
		start = label.exact
	}
	if start < 0 {
		return false
	}
	value := strings.Trim(text[at+1:], " \t")
	return value == "" || label.quoteWidth != 0 && emptyMemberValue(value, label.quoteWidth)
}

func (f fieldFrame) foldAtEnd(text string, exact bool) authorizationFold {
	last := f.last
	if last.end == 0 || last.end < len(text) {
		return noAuthorizationFold
	}
	value := text[last.start:last.end]
	if f.schemeLabel >= last.label || endsWithEmptyField(text[last.label:], exact) {
		return emptyAuthorizationFold
	}
	if last.quoteWidth != 0 || text[last.label] == '\\' {
		return memberFoldAtEnd(value, last.quoteWidth)
	}
	return activeAuthorizationFold
}

func memberFoldAtEnd(value string, quoteWidth int) authorizationFold {
	if openQuotedValue(value, quoteWidth) {
		return emptyAuthorizationFold
	}
	if len(value) > 2 && quotedEnd(value, 0) == len(value) {
		return noAuthorizationFold
	}
	return activeAuthorizationFold
}
