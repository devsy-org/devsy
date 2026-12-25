package redact

import (
	"slices"
	"strings"
)

// The functions here find the same ranges as the regular expressions in
// text_regex_test.go, in one pass over the text and a few searches for keywords,
// so cost stays near linear however the input is shaped. textscan_test.go
// checks both against each other.

func scanRuleSpans(value string, flags ruleFlags) []matchSpan {
	lower := asciiLower(value)
	var spans []matchSpan
	for _, m := range scanHeadersLowered(value, lower, flags.folded) {
		if m.prefixEnd < m.end {
			spans = append(spans, matchSpan{m.prefixEnd, m.end})
		}
	}
	spans = append(spans, scanUserinfo(value)...)
	spans = append(spans, scanKeyValues(value)...)
	spans = append(spans, scanFlagValues(value)...)
	spans = append(spans, scanSecretSetValues(value, lower)...)
	spans = append(spans, scanTokenWordValues(value, lower)...)
	spans = append(spans, scanSchemelessDSN(value)...)
	spans = append(spans, scanBearer(value, lower)...)
	spans = append(spans, scanBasic(value, lower)...)
	return append(spans, scanShapes(value)...)
}

func isWordByte(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_'
}

func wordStart(text string, i int) bool {
	return i == 0 || !isWordByte(text[i-1])
}

func skipBlanks(text string, i int) int {
	for i < len(text) && isBlankByte(text[i]) {
		i++
	}
	return i
}

// isRegexSpace is a blank or a line break: a byte that ends a value.
func isRegexSpace(c byte) bool {
	return isBlankByte(c) || c == '\n' || c == '\r'
}

func lineEnd(text string, i int) int {
	if n := strings.IndexAny(text[i:], "\r\n"); n >= 0 {
		return i + n
	}
	return len(text)
}

// sortedHits lists where any of words starts in text, in order.
func sortedHits(text string, words []string) []int {
	var hits []int
	for _, word := range words {
		for from := 0; ; {
			i := strings.Index(text[from:], word)
			if i < 0 {
				break
			}
			hits = append(hits, from+i)
			from += i + 1
		}
	}
	slices.Sort(hits)
	return hits
}

func headerWords() []string {
	return []string{"authorization", "cookie", "x-api-key"}
}

func scanHeadersLowered(text, lower string, folded bool) []headerMatch {
	var matches []headerMatch
	consumed := 0
	for _, i := range sortedHits(lower, headerWords()) {
		if i < consumed || !wordStart(text, i) {
			continue
		}
		prefixEnd, ok := headerPrefixEnd(lower, i)
		if !ok {
			continue
		}
		end := headerValueEnd(lower, prefixEnd, folded)
		matches = append(matches, headerMatch{prefixEnd: prefixEnd, end: end})
		consumed = end
	}
	return matches
}

// headerPrefixEnd matches name, blanks, : or =, blanks.
func headerPrefixEnd(lower string, i int) (int, bool) {
	p := i
	switch {
	case strings.HasPrefix(lower[i:], "authorization"):
		p += len("authorization")
	case strings.HasPrefix(lower[i:], "cookie"):
		p += len("cookie")
		if p < len(lower) && lower[p] == '2' {
			p++
		}
	default:
		p += len("x-api-key")
	}
	return assignEnd(lower, skipBlanks(lower, p))
}

func assignEnd(text string, p int) (int, bool) {
	if p >= len(text) || (text[p] != ':' && text[p] != '=') {
		return 0, false
	}
	return skipBlanks(text, p+1), true
}

func lineBreakLen(text string, i int) int {
	switch {
	case strings.HasPrefix(text[i:], "\r\n"):
		return 2
	case i < len(text) && (text[i] == '\r' || text[i] == '\n'):
		return 1
	}
	return 0
}

// headerValueEnd ends the value at the line, or, for folded headers, after
// the continuation lines that start with a blank.
func headerValueEnd(lower string, p int, folded bool) int {
	if !folded {
		return lineEnd(lower, p)
	}
	start := p
	if n := lineBreakLen(lower, p); n > 0 {
		if scheme := schemeEnd(lower, skipBlanks(lower, p+n)); scheme > 0 {
			start = scheme
		}
	}
	return continuationEnd(lower, lineEnd(lower, start))
}

// continuationEnd extends end over the lines that start with a blank. A line
// of blanks only is part of the fold, so the lines after it stay in the value.
func continuationEnd(lower string, end int) int {
	for {
		n := lineBreakLen(lower, end)
		if n == 0 {
			return end
		}
		first := skipBlanks(lower, end+n)
		if first == end+n {
			return end
		}
		end = lineEnd(lower, first)
	}
}

// schemeEnd returns the end of basic or bearer at p when it is a whole
// word, or 0.
func schemeEnd(lower string, p int) int {
	for _, scheme := range []string{basicWord, bearerWord} {
		if strings.HasPrefix(lower[p:], scheme) {
			end := p + len(scheme)
			if end == len(lower) || !isWordByte(lower[end]) {
				return end
			}
		}
	}
	return 0
}

// separatorValue is the value after the separator at sep. A colon followed by
// an equals sign is one separator, as in a Go declaration, unless nothing
// follows it; then the equals sign is the value.
func separatorValue(text string, sep int) (start, end int) {
	if text[sep] == ':' && sep+1 < len(text) && text[sep+1] == '=' {
		start = skipBlanks(text, sep+2)
		if end = secretValueEnd(text, start); end > start {
			return start, end
		}
	}
	start = skipBlanks(text, sep+1)
	return start, secretValueEnd(text, start)
}

// scanKeyValues masks the value after each : or = whose key token is a
// credential word.
func scanKeyValues(text string) []matchSpan {
	var spans []matchSpan
	consumed := 0
	for from := 0; from < len(text); {
		n := strings.IndexAny(text[from:], ":=")
		if n < 0 {
			break
		}
		sep := from + n
		from = sep + 1
		if sep < consumed || !credentialName(text, consumed, sep) {
			continue
		}
		if p, end := separatorValue(text, sep); end > p {
			end = extendEarlyClose(text, p, end)
			spans = append(spans, matchSpan{p, end})
			consumed = end
		}
	}
	return spans
}

// credentialName judges the key before the separator at sep: the run of key
// bytes next to it, not reaching back before floor, or the whole of a quoted
// key such as "api key". A quoted key may begin inside the value just masked,
// as the quotes of that value can be the quotes of the key: in
// token:"api key":x the text x is the value of "api key". The regex reference
// reads it the same way.
func credentialName(text string, floor, sep int) bool {
	return credentialKey(keyTokenBefore(text, floor, sep)) ||
		credentialKey(quotedKeyBefore(text, 0, sep))
}

// maxQuotedKey bounds a quoted key, with the room a few words need.
const maxQuotedKey = 64

// quotedKeyBefore is the text between the quotes of a key of several words,
// such as "api key", that ends right before the separator at sep, past
// blanks. The words are key bytes and spaces, on one line and at most
// maxQuotedKey bytes. It is empty for any other text, so a quoted shell
// expression or an escaped quote in a string literal is not read as a key.
func quotedKeyBefore(text string, floor, sep int) string {
	end := skipBack(text, sep, floor, isBlankByte)
	if end <= floor || (text[end-1] != '"' && text[end-1] != '\'') {
		return ""
	}
	quote := text[end-1]
	for i := end - 2; i >= floor && end-i <= maxQuotedKey+2; i-- {
		switch text[i] {
		case quote:
			return wordsKey(text[i+1 : end-1])
		case '\n', '\r':
			return ""
		}
	}
	return ""
}

// wordsKey returns key when it is key bytes and spaces with a space in it,
// and "" otherwise.
func wordsKey(key string) string {
	if !strings.Contains(key, " ") {
		return ""
	}
	for i := range len(key) {
		if !isKeyByte(key[i]) && key[i] != ' ' {
			return ""
		}
	}
	return key
}

// keyTokenBefore is the run of key bytes before the separator at sep, past an
// optional closing quote and blanks, and not reaching back before floor.
func keyTokenBefore(text string, floor, sep int) string {
	end := skipBack(text, sep, floor, isBlankByte)
	if end > floor && (text[end-1] == '"' || text[end-1] == '\'') {
		end--
	}
	return text[skipBack(text, end, floor, isKeyByte):end]
}

// skipBack moves from toward floor over the bytes before it that keep accepts.
func skipBack(text string, from, floor int, keep func(byte) bool) int {
	for from > floor && keep(text[from-1]) {
		from--
	}
	return from
}

// isBlankByte is the horizontal whitespace of every rule: space, tab, vertical
// tab and form feed. It separates a word from its value and ends a value, so
// no rule reads a blank that another rule does not. The regex reference in
// text_regex_test.go spells the same class.
func isBlankByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\v' || c == '\f'
}

func isKeyByte(c byte) bool {
	return isWordByte(c) || c == '.' || c == '-'
}

// secretValueEnd ends a quoted value (backslash escapes, unterminated is
// fine) or a bare value that runs to white space or &.
func secretValueEnd(text string, p int) int {
	if p >= len(text) {
		return p
	}
	if q := text[p]; q == '"' || q == '\'' {
		return quotedEnd(text, p, q)
	}
	end := p
	for end < len(text) && !isRegexSpace(text[end]) && text[end] != '&' {
		end++
	}
	return end
}

func quotedEnd(text string, p int, quote byte) int {
	end := p + 1
	for end < len(text) {
		if escapedPair(text, end) {
			end += 2
			continue
		}
		if c := text[end]; c == quote || c == '\\' || c == '\r' || c == '\n' {
			break
		}
		end++
	}
	return skipByte(text, skipByte(text, end, '\\'), quote)
}

// escapedPair reports a backslash that escapes a following byte other than a
// line break.
func escapedPair(text string, i int) bool {
	return text[i] == '\\' && i+1 < len(text) && text[i+1] != '\r' && text[i+1] != '\n'
}

func skipByte(text string, i int, c byte) int {
	if i < len(text) && text[i] == c {
		return i + 1
	}
	return i
}

const (
	basicWord  = "basic"
	bearerWord = "bearer"
)

func scanBearer(text, lower string) []matchSpan {
	var spans []matchSpan
	consumed := 0
	for _, i := range sortedHits(lower, []string{"bearer"}) {
		if i < consumed || !wordStart(text, i) {
			continue
		}
		if start, end := bearerToken(text, i+len("bearer")); end > start {
			spans = append(spans, matchSpan{start, end})
			consumed = valueResume(lower, start, end)
		}
	}
	return spans
}

// valueResume is where scanning goes on after a masked value. A value that is
// itself a scheme word is not consumed, so the word keeps its own value:
// "Bearer Bearer x" masks both.
func valueResume(lower string, start, end int) int {
	if word := lower[start:end]; word == basicWord || word == bearerWord {
		return start
	}
	return end
}

// bearerToken tries "bearer : token" and then "bearer token".
func bearerToken(text string, p int) (int, int) {
	q := skipBlanks(text, p)
	if q < len(text) && text[q] == ':' {
		start := skipBlanks(text, q+1)
		if end := bearerTokenEnd(text, start); end > start {
			return start, end
		}
	}
	if q == p {
		return 0, 0
	}
	return q, bearerTokenEnd(text, q)
}

func bearerTokenEnd(text string, p int) int {
	for p < len(text) && !isRegexSpace(text[p]) && !strings.ContainsRune("\"',;&", rune(text[p])) {
		p++
	}
	return p
}

func isBasicByte(c byte) bool {
	return isWordByte(c) || c == '+' || c == '/' || c == '-'
}

func scanBasic(text, lower string) []matchSpan {
	var spans []matchSpan
	consumed := 0
	for _, i := range sortedHits(lower, []string{basicWord}) {
		if i < consumed || !wordStart(text, i) {
			continue
		}
		start, end, ok := basicToken(text, i+len(basicWord))
		if !ok {
			continue
		}
		if decodesToUserPassword(text[start:end]) {
			spans = append(spans, matchSpan{start, end})
			consumed = end
		}
	}
	return spans
}

// basicToken matches blanks, base64 bytes and up to two = pads. How many
// bytes there must be is left to the caller's decoding check.
func basicToken(text string, p int) (start, end int, ok bool) {
	start = skipBlanks(text, p)
	if start == p {
		return 0, 0, false
	}
	end = start
	for end < len(text) && isBasicByte(text[end]) {
		end++
	}
	if end == start {
		return 0, 0, false
	}
	for pad := 0; pad < 2 && end < len(text) && text[end] == '='; pad++ {
		end++
	}
	return start, end, true
}

func scanShapes(text string) []matchSpan {
	var spans []matchSpan
	consumed := 0
	for _, i := range sortedHits(text, []string{"dvsy_", "sess_"}) {
		if i < consumed || !wordStart(text, i) {
			continue
		}
		end := i + len("dvsy_")
		for end < len(text) && (isWordByte(text[end]) || text[end] == '-') {
			end++
		}
		if end-i-len("dvsy_") >= 8 {
			spans = append(spans, matchSpan{i, end})
			consumed = end
		}
	}
	return spans
}

// scanUserinfo masks from after scheme:// to the last @ of the line. A
// password may hold white space, quotes and a slash, so no shorter rule is
// safe; prose that follows a URL on the same line is masked with it.
func scanUserinfo(text string) []matchSpan {
	var spans []matchSpan
	consumed := 0
	cache := lastAtCache{end: -1, at: -1}
	for from := 0; ; {
		found := strings.Index(text[from:], "://")
		if found < 0 {
			return spans
		}
		i := from + found
		from = i + 1
		if i < consumed || !hasScheme(text[:i]) {
			continue
		}
		at := cache.lastAt(text, i+3)
		if at > i+3 {
			spans = append(spans, matchSpan{i + 3, at})
		}
		if at >= i+3 {
			consumed = at + 1
		}
	}
}

// lastAtCache remembers the last @ of the line it last searched.
type lastAtCache struct{ end, at int }

func (c *lastAtCache) lastAt(text string, from int) int {
	if from > c.end {
		c.end = lineEnd(text, from)
		c.at = strings.LastIndexByte(text[from:c.end], '@')
		if c.at >= 0 {
			c.at += from
		}
	}
	return c.at
}
