package redact

type tokenQuotes struct {
	single, double tokenQuoteWindow
}

func (q *tokenQuotes) valueAt(text string, start int) (matchSpan, bool) {
	if start < len(text) {
		switch text[start] {
		case '\'':
			return q.single.valueAt(text, start)
		case '"':
			return q.double.valueAt(text, start)
		}
	}
	end := bearerTokenEnd(text, start)
	return matchSpan{start, end}, tokenValueShape(text[start:end])
}

type tokenQuoteWindow struct {
	end, lastLetter, lastDigit int
	scanned                    int // body bytes scanned, for the work test
}

func (w *tokenQuoteWindow) valueAt(text string, start int) (matchSpan, bool) {
	from := start + 1
	// A same-kind quote before end was the second byte of an escape pair.
	// Starting just after it follows the same scan to the same end.
	if start >= w.end {
		w.scan(text, start)
	}
	span := matchSpan{from, w.end}
	if w.end-from < minTokenWordBytes || w.lastLetter < from || w.lastDigit < from {
		return span, false
	}
	return span, !looksLikeDate(text[from:w.end])
}

func (w *tokenQuoteWindow) scan(text string, start int) {
	quote := text[start]
	w.lastLetter, w.lastDigit = 0, 0
	end := start + 1
	for end < len(text) {
		c := text[end]
		if escapedPair(text, end) {
			w.note(text[end+1], end+1)
			end += 2
			continue
		}
		if c == quote || c == '\\' || isLineBreak(c) {
			break
		}
		w.note(c, end)
		end++
	}
	w.end = end
	w.scanned += end - (start + 1)
}

func (w *tokenQuoteWindow) note(c byte, offset int) {
	switch {
	case isLetter(c):
		w.lastLetter = offset
	case '0' <= c && c <= '9':
		w.lastDigit = offset
	}
}
