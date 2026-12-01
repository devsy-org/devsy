package redact

import (
	"bytes"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

const authMarker = "AUTH"

var credentialFields = []string{
	"Authorization", "Proxy-Authorization", "Cookie", "Set-Cookie", "Cookie2", "Set-Cookie2",
	"X-Api-Key", "X-Auth-Token", "X-Amz-Security-Token",
}

var sensitiveKeyMarkers = []string{
	"PASSWORD", "PASSWD", "TOKEN", "SECRET", "API_KEY", "APIKEY",
	authMarker, "CREDENTIAL", "PRIVATE_KEY", "ACCESS_KEY", "JWT", "PASSPHRASE",
}

var (
	fieldSeparators = strings.NewReplacer("-", "", "_", "", ".", "")
	// Quoted member names and decoded JSON keys also split on these.
	keySeparators = strings.NewReplacer(
		"-",
		"",
		"_",
		"",
		".",
		"",
		" ",
		"",
		"\t",
		"",
		"/",
		"",
		":",
		"",
		"$",
		"",
	)
	fieldCase    = strings.NewReplacer("\u017f", "S", "\u212a", "K", "\ufffd", "")
	textMarkers  = credentialTextMarkers()
	shortestName = shortestMarkerLength()
)

func shortestMarkerLength() int {
	shortest := len(authMarker)
	for _, marker := range textMarkers {
		shortest = min(shortest, len(marker))
	}
	return shortest
}

func credentialTextMarkers() []string {
	markers := make([]string, 0, len(credentialFields)+len(sensitiveKeyMarkers))
	for _, names := range [][]string{credentialFields, sensitiveKeyMarkers} {
		for _, name := range names {
			if name != authMarker {
				markers = append(markers, fieldSeparators.Replace(strings.ToUpper(name)))
			}
		}
	}
	return markers
}

func exactCredentialName(key string) bool {
	for _, names := range [][]string{credentialFields, sensitiveKeyMarkers} {
		for _, name := range names {
			if name != authMarker && strings.EqualFold(key, name) {
				return true
			}
		}
	}
	return false
}

func credentialTextName(name string, wide bool) bool {
	if len(name) < shortestName {
		return false
	}
	if asciiFieldName(name) {
		return asciiCredentialName(name, wide)
	}
	// Keep the two non-ASCII folds that the old case-insensitive patterns accepted.
	if !utf8.ValidString(name) {
		name = strings.ToValidUTF8(name, "")
	}
	if strings.ContainsAny(name, "\u017f\u212a\ufffd") {
		name = fieldCase.Replace(name)
	}
	name = strings.ToUpper(name)
	separators := fieldSeparators
	if wide {
		separators = keySeparators
	}
	return hasTextMarker([]byte(separators.Replace(name))) ||
		hasAuthComponent(name, wide) || strings.HasSuffix(name, authMarker)
}

func asciiFieldName(name string) bool {
	for i := range len(name) {
		if name[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func asciiCredentialName(name string, wide bool) bool {
	var buf [128]byte
	n, component := 0, 0
	for i := range len(name) {
		c := name[i]
		if fieldSeparatorFor(rune(c), wide) {
			if equalAuth(name[component:i]) {
				return true
			}
			component = i + 1
			continue
		}
		buf[n] = upperASCII(c)
		n++
		if n == len(buf) {
			if hasTextMarker(buf[:]) {
				return true
			}
			n = copy(buf[:], buf[n-longestTextMarker+1:])
		}
	}
	return hasTextMarker(buf[:n]) || equalAuth(name[component:]) || authSuffix(name)
}

func authSuffix(name string) bool {
	return len(name) >= len(authMarker) &&
		strings.EqualFold(name[len(name)-len(authMarker):], authMarker)
}

func equalAuth(component string) bool {
	return len(component) == len(authMarker) && strings.EqualFold(component, authMarker)
}

func upperASCII(c byte) byte {
	if c >= 'a' && c <= 'z' {
		return c - ('a' - 'A')
	}
	return c
}

var longestTextMarker = maxTextMarkerLength()

func maxTextMarkerLength() int {
	longest := 0
	for _, marker := range textMarkers {
		longest = max(longest, len(marker))
	}
	return longest
}

func hasTextMarker(joined []byte) bool {
	for _, marker := range textMarkers {
		if bytes.Contains(joined, []byte(marker)) {
			return true
		}
	}
	return false
}

func hasAuthComponent(name string, wide bool) bool {
	for start := 0; ; {
		index := strings.Index(name[start:], authMarker)
		if index < 0 {
			return false
		}
		start += index
		end := start + len(authMarker)
		if (start == 0 || fieldSeparatorFor(rune(name[start-1]), wide)) &&
			(end == len(name) || fieldSeparatorFor(rune(name[end]), wide)) {
			return true
		}
		start = end
	}
}

func fieldSeparator(c rune) bool {
	return c == '-' || c == '_' || c == '.'
}

func fieldSeparatorFor(c rune, wide bool) bool {
	return fieldSeparator(c) || wide && keySeparator(c)
}

func keySeparator(c rune) bool {
	return c == ' ' || c == '\t' || c == '/' || c == ':' || c == '$'
}

func decodedCredentialName(key string) bool {
	start, _ := fieldNameStart(key, false, true)
	return start == 0 && credentialTextName(key, true)
}

func credentialBefore(text string, at int) fieldLabel {
	end := len(strings.TrimRight(text[:at], " \t"))
	nameEnd := fieldQuoteStart(text, end)
	member := nameEnd != end
	start, suffix := fieldNameStart(text[:nameEnd], true, member)
	name := text[start:nameEnd]
	if member {
		open := fieldQuoteStart(text, start)
		if open == start {
			return fieldLabel{start: -1, exact: -1}
		}
		return fieldLabel{
			start:      credentialStart(name, open, true),
			exact:      literalFieldStart(name, open),
			quoteWidth: start - open,
		}
	}
	return fieldLabel{
		start: bareCredentialStart(text[:nameEnd], start, suffix),
		exact: headerSuffixStart(text[:end], start),
	}
}

type fieldLabel struct {
	start, exact, quoteWidth int
}

func credentialStart(name string, start int, wide bool) int {
	if credentialTextName(decodeFieldName(name, wide), wide) {
		return start
	}
	return -1
}

func bareCredentialStart(text string, start, suffix int) int {
	if match := credentialStart(text[start:], start, false); match >= 0 || suffix < 0 {
		return match
	}
	return credentialStart(text[suffix:], suffix, false)
}

func literalFieldStart(name string, start int) int {
	if len(name) < shortestLiteralField || len(name) > longestLiteralField {
		return -1
	}
	for _, field := range credentialFields {
		if strings.EqualFold(name, field) {
			return start
		}
	}
	return -1
}

func headerSuffixStart(text string, start int) int {
	if len(text)-start < shortestLiteralField || !literalFieldEnd(text[len(text)-1]) {
		return -1
	}
	for at := max(start, len(text)-longestLiteralField); at <= len(text)-shortestLiteralField; at++ {
		if fieldWordBoundary(text, at) && literalFieldStart(text[at:], at) >= 0 {
			return at
		}
	}
	return -1
}

var shortestLiteralField, longestLiteralField = literalFieldWidths()

func literalFieldWidths() (int, int) {
	shortest, longest := len(credentialFields[0]), 0
	for _, field := range credentialFields {
		foldedWidth := 0
		for _, r := range field {
			foldedWidth += maxFoldWidth(r)
		}
		shortest = min(shortest, len(field))
		longest = max(longest, foldedWidth)
	}
	return shortest, longest
}

func maxFoldWidth(r rune) int {
	width := utf8.RuneLen(r)
	for fold := unicode.SimpleFold(r); fold != r; fold = unicode.SimpleFold(fold) {
		width = max(width, utf8.RuneLen(fold))
	}
	return width
}

func literalFieldEnd(c byte) bool {
	return literalFieldEnds[c]
}

var literalFieldEnds = fieldEndBytes()

func fieldEndBytes() [256]bool {
	var ends [256]bool
	for _, field := range credentialFields {
		last, _ := utf8.DecodeLastRuneInString(field)
		for folded := last; ; {
			var encoded [utf8.UTFMax]byte
			size := utf8.EncodeRune(encoded[:], folded)
			ends[encoded[size-1]] = true
			folded = unicode.SimpleFold(folded)
			if folded == last {
				break
			}
		}
	}
	return ends
}

func fieldWordBoundary(text string, at int) bool {
	return (at > 0 && asciiWord(text[at-1])) != asciiWord(text[at])
}

func asciiWord(b byte) bool {
	return b|32 >= 'a' && b|32 <= 'z' || b >= '0' && b <= '9' || b == '_'
}

func fieldQuoteStart(text string, end int) int {
	if end == 0 {
		return end
	}
	switch text[end-1] {
	case '"':
		if end == 1 || text[end-2] != '\\' {
			return end - 1
		}
		return len(strings.TrimRight(text[:end-1], `\`))
	case '\'':
		return end - 1
	default:
		return end
	}
}

func fieldNameStart(text string, escaped, wide bool) (int, int) {
	end, suffix := len(text), -1
	for end > 0 {
		if fieldNameByteFor(text[end-1], wide) {
			end--
			continue
		}
		if escaped && text[end-1] == '\\' {
			if r := fieldNameEscape(text[end:], wide); r != 0 {
				runStart := len(strings.TrimRight(text[:end], `\`))
				suffix = bareEscapeBoundary(suffix, end, runStart, r)
				end = runStart
				continue
			}
		}
		r, width := utf8.DecodeLastRuneInString(text[:end])
		if !fieldNameRune(r) {
			break
		}
		end -= width
	}
	return end, suffix
}

// Bare headers that used to start at the last slash can still carry a secret.
func bareEscapeBoundary(suffix, end, runStart int, r rune) int {
	if suffix >= 0 {
		return suffix
	}
	if !fieldNameRune(r) {
		return end
	}
	if end-runStart > 1 {
		return end - 1
	}
	return -1
}

func fieldNameRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == utf8.RuneError
}

func fieldNameEscape(text string, wide bool) rune {
	if len(text) < 5 || text[0] != 'u' {
		return 0
	}
	value, err := strconv.ParseUint(text[1:5], 16, 16)
	r := rune(value)
	if err != nil || !escapedFieldRune(r, wide) {
		return 0
	}
	return r
}

func escapedFieldRune(r rune, wide bool) bool {
	return fieldNameRune(r) || fieldSeparatorFor(r, wide) || utf16.IsSurrogate(r)
}

func decodeFieldName(text string, wide bool) string {
	if !strings.Contains(text, `\`) {
		return text
	}
	var decoded strings.Builder
	for text != "" {
		i := strings.IndexByte(text, '\\')
		if i < 0 {
			decoded.WriteString(text)
			break
		}
		decoded.WriteString(text[:i])
		r, rest := decodeNameEscape(text[i:], wide)
		decoded.WriteRune(r)
		text = rest
	}
	return decoded.String()
}

func decodeNameEscape(text string, wide bool) (rune, string) {
	unit := strings.TrimLeft(text, `\`)
	r := fieldNameEscape(unit, wide)
	rest := unit[5:]
	if !utf16.IsSurrogate(r) {
		return r, rest
	}
	if next := strings.TrimLeft(rest, `\`); len(rest)-len(next) == len(text)-len(unit) {
		if pair := utf16.DecodeRune(r, fieldNameEscape(next, wide)); pair != utf8.RuneError {
			return pair, next[5:]
		}
	}
	return utf8.RuneError, rest
}

func fieldNameByteFor(b byte, wide bool) bool {
	return fieldNameByte(b) || wide && keySeparator(rune(b))
}

func fieldNameByte(b byte) bool {
	return b|32 >= 'a' && b|32 <= 'z' || b >= '0' && b <= '9' || fieldSeparator(rune(b))
}

func skipFieldSpace(text string, at int) int {
	return len(text) - len(strings.TrimLeft(text[at:], " \t"))
}

func quotedEnd(text string, start int) int {
	if start == len(text) || !fieldValueQuote(text[start]) {
		return start
	}
	quote := text[start]
	for i := start + 1; i < len(text); i++ {
		switch text[i] {
		case quote:
			return i + 1
		case '\\':
			i++
			if atLineEnd(text, i) {
				return start
			}
		case '\r', '\n':
			return start
		}
	}
	return start
}

func fieldValueQuote(c byte) bool {
	return c == '"' || c == '\''
}
