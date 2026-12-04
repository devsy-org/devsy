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
	closedStart  int
	closedEnd    int
}

type priorFieldFrame struct {
	frame      fieldFrame
	outerStart int
	enabled    bool
}

type fieldScan struct {
	text, mask    string
	folded        bool
	completeFolds bool
	emit          func(int, int, byte)
}

func (r *Redactor) scanFieldSpans(text string, emit func(int, int, byte)) authorizationFold {
	scan := fieldScan{text: text, mask: r.Mask(), folded: r != nil && r.foldedHeaders, emit: emit}
	return scan.scan()
}

func (s fieldScan) scan() authorizationFold {
	text := s.text
	expanded := fieldFrame{schemeLabel: -1}
	exact := fieldFrame{schemeLabel: -1}
	prior := priorFieldFrame{frame: fieldFrame{schemeLabel: -1}, outerStart: -1}
	for from := 0; from < len(text); {
		delimiter := nextFieldDelimiter(text[from:])
		if delimiter < 0 {
			break
		}
		at := from + delimiter
		from = at + 1
		var shadow fieldSpan
		if at < expanded.closedEnd {
			shadow = s.framePrior(&prior, expanded.closedStart, at)
		}
		label := credentialBefore(text, at)
		end := shadow.end
		if max(label.start, label.exact) >= 0 {
			span := s.span(label, skipFieldSpace(text, from))
			expandedStart := s.frame(&expanded, span, false)
			span.label = label.exact
			exactStart := s.frame(&exact, span, true)
			s.emitUnion(expandedStart, exactStart)
			end = max(end, expandedStart.end, exactStart.end)
		}
		if shadow.end > shadow.start {
			s.emitSpan(shadow)
		}
		from = s.resume(from, end)
	}
	if s.emit != nil {
		return noAuthorizationFold
	}
	return max(
		expanded.foldAtEnd(text, s.mask, false),
		exact.foldAtEnd(text, s.mask, true),
		prior.frame.foldAtEnd(text, s.mask, false),
	)
}

func nextFieldDelimiter(text string) int {
	// Comma-separated members usually put the next delimiter nearby.
	prefix := min(len(text), 64)
	for i := range prefix {
		if text[i] == ':' || text[i] == '=' {
			return i
		}
	}
	if at := strings.IndexAny(text[prefix:], ":="); at >= 0 {
		return prefix + at
	}
	return -1
}

// A newly recognized outer member cannot hide a fold the old matcher saw.
func (s fieldScan) framePrior(prior *priorFieldFrame, outerStart, at int) fieldSpan {
	if prior.outerStart != outerStart {
		prior.outerStart = outerStart
		delimiter := len(strings.TrimRight(s.text[:outerStart], " \t")) - 1
		prior.enabled = priorCredentialBefore(s.text, delimiter).start < 0
	}
	if !prior.enabled {
		return fieldSpan{}
	}
	label := priorCredentialBefore(s.text, at)
	if label.start < outerStart {
		return fieldSpan{}
	}
	return s.frame(&prior.frame, s.span(label, skipFieldSpace(s.text, at+1)), false)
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
	return fieldSpan{
		label: label.start, start: start, end: end, quoteWidth: label.quoteWidth,
	}
}

func (s fieldScan) emitUnion(a, b fieldSpan) {
	if s.emit == nil {
		return
	}
	if b.end > b.start && (a.end <= a.start || b.start < a.start) {
		a, b = b, a
	}
	s.emitSpan(a)
	// The writer already covered an identical range with the first mask.
	if b.end > b.start && (b.start != a.start || b.end != a.end) {
		s.emitSpan(b)
	}
}

func (s fieldScan) emitSpan(span fieldSpan) {
	if span.end <= span.start || s.emit == nil {
		return
	}
	start, end := span.start, span.end
	var quote byte
	if span.quoteWidth != 0 && end >= start+2 {
		tail := commaTail(s.text[end:])
		tail = tail[skipFieldSpace(tail, 0):]
		if strings.HasPrefix(tail, `\\\`) {
			quote = s.maskQuote(start, end, tail)
		}
	}
	s.emit(start, end, quote)
}

func (s fieldScan) maskQuote(start, end int, tail string) byte {
	// A bare mask cannot safely introduce a deep sibling on re-entry.
	if deepMemberSibling(tail) &&
		quotedEnd(s.text, start) == end && !strings.ContainsAny(s.mask, "\\\r\n") &&
		strings.IndexByte(s.mask, s.text[start]) < 0 {
		return s.text[start]
	}
	return 0
}

func commaTail(tail string) string {
	if len(tail) < 5 {
		return ""
	}
	if tail[0] == ' ' || tail[0] == '\t' {
		tail = tail[skipFieldSpace(tail, 0):]
	}
	if tail == "" || tail[0] != ',' {
		return ""
	}
	return tail[1:]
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
	span.end = s.bareSpanEnd(span.start)
	state.headerEnd = span.end
	return !s.completeFolds || !s.maskedLine(s.text[span.start:span.end])
}

func (s fieldScan) maskedLine(value string) bool {
	return strings.Trim(value, " \t") == strings.Trim(s.mask, " \t")
}

func (s fieldScan) bareSpanEnd(start int) int {
	end := lineEnd(s.text, start)
	if !s.folded {
		return end
	}
	if next := s.bareSchemeEnd(start, end); next > end {
		return next + indentedFoldTail.FindStringIndex(s.text[next:])[1]
	}
	return start + memberFoldTail.FindStringIndex(s.text[start:])[1]
}

func (s fieldScan) bareSchemeEnd(start, end int) int {
	if start == end || end == len(s.text) {
		return end
	}
	next := end + 1
	if strings.HasPrefix(s.text[end:], "\r\n") {
		next++
	}
	value := s.text[start:end]
	if authorizationSchemeStart.MatchString(s.text[next:]) &&
		(s.completeFolds && s.maskedLine(value) || bareValueMayContinue(value, s.mask)) {
		return lineEnd(s.text, next)
	}
	return end
}

func (s fieldScan) frameMember(state *fieldFrame, span *fieldSpan) bool {
	if span.label < state.rawMemberEnd {
		return false
	}
	framedEnd := span.end
	state.rawMemberEnd = framedEnd
	if s.emit == nil && coveredFold(s.text, span) == foldScheme {
		state.schemeLabel = span.label
	}
	mode := s.memberMode()
	if span.label < state.member.end {
		if !s.folded || state.member.reach(s.text, s.mask, span, mode) <= state.member.end {
			return false
		}
	} else if !memberToMask(s.text, s.mask, span, mode) {
		return false
	}
	state.setMember(span, framedEnd)
	return true
}

func (s fieldScan) memberMode() fieldMaskMode {
	switch {
	case s.completeFolds:
		return maskCompleteFold
	case s.folded:
		return maskFoldedField
	default:
		return maskPlainField
	}
}

func (f *fieldFrame) setMember(span *fieldSpan, framedEnd int) {
	f.member.set(span.end)
	if framedEnd > span.start {
		f.closedStart, f.closedEnd = span.start, framedEnd
	}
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

func (f fieldFrame) foldAtEnd(text, mask string, exact bool) authorizationFold {
	last := f.last
	if last.end == 0 || last.end < len(text) {
		return noAuthorizationFold
	}
	value := text[last.start:last.end]
	if f.schemeLabel >= last.label || endsWithEmptyField(text[last.label:], exact) {
		return emptyAuthorizationFold
	}
	if last.quoteWidth != 0 {
		return memberFoldAtEnd(value, last.quoteWidth)
	}
	if bareValueMayContinue(value, mask) {
		return emptyAuthorizationFold
	}
	return activeAuthorizationFold
}

// A closed prefix does not establish the end of a bare field.
func bareValueMayContinue(value, mask string) bool {
	if value == "" {
		return false
	}
	if fieldValueQuote(value[0]) {
		return skipFieldSpace(value, quotedEnd(value, 0)) < len(value)
	}
	if width := escapedQuoteWidth(value); width != 0 {
		return skipFieldSpace(value, escapedQuoteEnd(value, width)) < len(value)
	}
	rest, masked := strings.CutPrefix(value, mask[skipFieldSpace(mask, 0):])
	return !masked || skipFieldSpace(rest, 0) < len(rest)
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
