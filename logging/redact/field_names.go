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
	authMarker, "CREDENTIAL", "PRIVATE_KEY", "ACCESS_KEY",
}

var (
	fieldSeparators = strings.NewReplacer("-", "", "_", "", ".", "")
	fieldCase       = strings.NewReplacer("\u017f", "S", "\u212a", "K", "\ufffd", "")
	textMarkers     = credentialTextMarkers()
)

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

func credentialTextName(name string) bool {
	if len(name) < len(authMarker) {
		return false
	}
	if asciiFieldName(name) {
		return asciiCredentialName(name)
	}
	// Keep the two non-ASCII folds that the old case-insensitive patterns accepted.
	if !utf8.ValidString(name) {
		name = strings.ToValidUTF8(name, "")
	}
	if strings.ContainsAny(name, "\u017f\u212a\ufffd") {
		name = fieldCase.Replace(name)
	}
	name = strings.ToUpper(name)
	return hasTextMarker([]byte(fieldSeparators.Replace(name))) || hasAuthComponent(name)
}

func asciiFieldName(name string) bool {
	for i := range len(name) {
		if name[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func asciiCredentialName(name string) bool {
	var buf [128]byte
	n, component := 0, 0
	for i := range len(name) {
		c := name[i]
		if fieldSeparator(rune(c)) {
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
	return hasTextMarker(buf[:n]) || equalAuth(name[component:])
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

func hasAuthComponent(name string) bool {
	for start := 0; ; {
		index := strings.Index(name[start:], authMarker)
		if index < 0 {
			return false
		}
		start += index
		end := start + len(authMarker)
		if (start == 0 || fieldSeparator(rune(name[start-1]))) &&
			(end == len(name) || fieldSeparator(rune(name[end]))) {
			return true
		}
		start = end
	}
}

func fieldSeparator(c rune) bool {
	return c == '-' || c == '_' || c == '.'
}

func decodedCredentialName(key string) bool {
	start, _ := fieldNameStart(key, false)
	return start == 0 && credentialTextName(key)
}

func credentialBefore(text string, at int) fieldLabel {
	end := len(strings.TrimRight(text[:at], " \t"))
	nameEnd := fieldQuoteStart(text, end)
	start, suffix := fieldNameStart(text[:nameEnd], true)
	name := text[start:nameEnd]
	member := nameEnd != end
	if member {
		open := fieldQuoteStart(text, start)
		if open == start {
			return fieldLabel{start: -1, exact: -1}
		}
		return fieldLabel{
			start:      credentialStart(name, open),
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

func credentialStart(name string, start int) int {
	if credentialTextName(decodeFieldName(name)) {
		return start
	}
	return -1
}

func bareCredentialStart(text string, start, suffix int) int {
	if match := credentialStart(text[start:], start); match >= 0 || suffix < 0 {
		return match
	}
	return credentialStart(text[suffix:], suffix)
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

func fieldNameStart(text string, escaped bool) (int, int) {
	end, suffix := len(text), -1
	for end > 0 {
		if fieldNameByte(text[end-1]) {
			end--
			continue
		}
		if escaped && text[end-1] == '\\' {
			if r := fieldNameEscape(text[end:]); r != 0 {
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

func fieldNameEscape(text string) rune {
	if len(text) < 5 || text[0] != 'u' {
		return 0
	}
	value, err := strconv.ParseUint(text[1:5], 16, 16)
	r := rune(value)
	if err != nil || !escapedFieldRune(r) {
		return 0
	}
	return r
}

func escapedFieldRune(r rune) bool {
	return fieldNameRune(r) || fieldSeparator(r) || utf16.IsSurrogate(r)
}

func decodeFieldName(text string) string {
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
		r, rest := decodeNameEscape(text[i:])
		decoded.WriteRune(r)
		text = rest
	}
	return decoded.String()
}

func decodeNameEscape(text string) (rune, string) {
	unit := strings.TrimLeft(text, `\`)
	r := fieldNameEscape(unit)
	rest := unit[5:]
	if !utf16.IsSurrogate(r) {
		return r, rest
	}
	if next := strings.TrimLeft(rest, `\`); len(rest)-len(next) == len(text)-len(unit) {
		if pair := utf16.DecodeRune(r, fieldNameEscape(next)); pair != utf8.RuneError {
			return pair, next[5:]
		}
	}
	return utf8.RuneError, rest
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
