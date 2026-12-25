package redact

// extendEarlyClose widens the span of a double-quoted member value in a quoted
// member, as in {"password":"..."}, that closes before the member does. A
// password with a quote in it, formatted into JSON without escaping, reads as
// a short string followed by the rest of the password. After the closing
// quote a well formed member holds only blanks and then a comma, a closing
// bracket or the end of the line, and a comma is followed by the next key. Any
// other byte means the string closed early, so the span runs on to the next
// comma that starts a next key, closing bracket or line end outside quotes. A line break
// right after the closing quote is read as the end of a member, so a tail on
// the next line is not covered.
func extendEarlyClose(text string, start, end int) int {
	if !closedQuotedValue(text, start, end) {
		return end
	}
	q := skipBlanks(text, end)
	if q < len(text) && text[q] == ',' && nextMemberStarts(text, q+1) {
		return end
	}
	if tail := memberTailEnd(text, q); tail > q {
		return tail
	}
	return end
}

// nextMemberStarts reports that what follows a comma at p-1 is the next key,
// a quoted string followed by a colon, or nothing more on the line. Any other
// quoted string may be the rest of the password.
func nextMemberStarts(text string, p int) bool {
	next := skipBlanks(text, p)
	if next >= len(text) || isLineBreak(text[next]) {
		return true
	}
	if text[next] != '"' {
		return false
	}
	end := quotedEnd(text, next, '"')
	if end-next < 2 || text[end-1] != '"' {
		return false
	}
	colon := skipBlanks(text, end)
	return colon < len(text) && text[colon] == ':'
}

// closedQuotedValue reports a double-quoted value, closing quote included, of
// a quoted member.
func closedQuotedValue(text string, start, end int) bool {
	return end-start >= 2 && text[start] == '"' && text[end-1] == '"' &&
		afterQuotedKey(text, start)
}

// afterQuotedKey reports that the separator before start follows a quoted key.
func afterQuotedKey(text string, start int) bool {
	i := skipBack(text, start, 0, isBlankByte)
	if i > 0 && text[i-1] == '=' && i > 1 && text[i-2] == ':' {
		i -= 2
	} else if i > 0 {
		i--
	}
	i = skipBack(text, i, 0, isBlankByte)
	return i > 0 && text[i-1] == '"'
}

// memberTailEnd is the end of the member tail from p: the next comma that
// starts a key or closing bracket outside quotes, or the line end.
func memberTailEnd(text string, p int) int {
	inString := false
	for ; p < len(text); p++ {
		c := text[p]
		switch {
		case isLineBreak(c):
			return p
		case escapedPair(text, p):
			p++
		case c == '"':
			inString = !inString
		case !inString && memberEndsAt(text, p):
			return p
		}
	}
	return p
}

func memberEndsAt(text string, p int) bool {
	return text[p] == '}' || text[p] == ']' || text[p] == ',' && nextMemberStarts(text, p+1)
}

func isLineBreak(c byte) bool { return c == '\r' || c == '\n' }
