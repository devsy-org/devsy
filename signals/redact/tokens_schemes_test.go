package redact

const basicPadMax = 2

// schemeScanner reads the Bearer and Basic values in the same pass as the
// token shapes. Production leaves them to the text rules; the tests use this
// to compare the shapes with their oracle.
type schemeScanner struct {
	tokenScanner
}

func scanTokensWithSchemes(text string) []matchSpan {
	scan := schemeScanner{tokenScanner: tokenScanner{text: text}}
	var spans []matchSpan
	for i := 0; i < len(text); {
		span, next := scan.at(i)
		if span.end > span.start {
			spans = append(spans, span)
		}
		i = max(next, i+1)
	}
	return spans
}

func (s *schemeScanner) at(i int) (matchSpan, int) {
	if c := s.text[i]; c == 'B' || c == 'b' {
		return s.scheme(i)
	}
	return s.tokenScanner.at(i)
}

func (s *schemeScanner) scheme(i int) (matchSpan, int) {
	span, next := schemeValue(s.text, i)
	if span.end > span.start {
		return span, next
	}
	return span, i + 1
}

func hasFoldedPrefix(text string, i int, word string) bool {
	if len(text)-i < len(word) {
		return false
	}
	for k := range len(word) {
		if lowerASCII(text[i+k]) != word[k] {
			return false
		}
	}
	return true
}

// schemeValue matches the value after a Bearer or Basic scheme word. next is
// where scanning goes on: past the value, or at it when the value is itself a
// scheme word, which then reads its own value.
func schemeValue(text string, i int) (span matchSpan, next int) {
	if !wordStart(text, i) {
		return matchSpan{}, 0
	}
	var start, end int
	switch {
	case hasFoldedPrefix(text, i, "bearer"):
		start, end = bearerValue(text, i+len("bearer"))
	case hasFoldedPrefix(text, i, "basic"):
		start, end = basicValue(text, i+len("basic"))
	}
	if end <= start {
		return matchSpan{}, 0
	}
	if word := asciiLower(text[start:end]); word == basicWord || word == bearerWord {
		return matchSpan{start, end}, start
	}
	return matchSpan{start, end}, end
}

func isBearerStop(c byte) bool {
	return isRegexSpace(c) || c == '"' || c == '\'' || c == ',' || c == ';' || c == '&'
}

func bearerEnd(text string, from int) int {
	for from < len(text) && !isBearerStop(text[from]) {
		from++
	}
	return from
}

// bearerValue accepts "Bearer: value" and "Bearer value"; a value may start
// with a colon in the second form.
func bearerValue(text string, p int) (start, end int) {
	q := skipBlanks(text, p)
	if q < len(text) && text[q] == ':' {
		start = skipBlanks(text, q+1)
		if end = bearerEnd(text, start); end > start {
			return start, end
		}
	}
	if q > p {
		return q, bearerEnd(text, q)
	}
	return 0, 0
}

// basicValue returns the value range of a token that decodes to user:password.
func basicValue(text string, p int) (start, end int) {
	start = skipBlanks(text, p)
	end = runEnd(text, start, isBasicByte)
	if start == p || end == start {
		return 0, 0
	}
	decodes := decodesToUserPassword(text[start:end])
	for pad := 0; pad < basicPadMax && end < len(text) && text[end] == '='; pad++ {
		end++
	}
	if !decodes {
		return 0, 0
	}
	return start, end
}
