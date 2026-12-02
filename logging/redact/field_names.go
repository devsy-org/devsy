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
	textMarkers  = credentialTextMarkers(sensitiveKeyMarkers)
	priorMarkers = credentialTextMarkers(unguardedEnvironmentMarkers)
	shortestName = shortestMarkerLength()
)

func shortestMarkerLength() int {
	shortest := len(authMarker)
	for _, marker := range textMarkers {
		shortest = min(shortest, len(marker))
	}
	return shortest
}

func credentialTextMarkers(keys []string) []string {
	markers := make([]string, 0, len(credentialFields)+len(keys))
	for _, names := range [][]string{credentialFields, keys} {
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
	return credentialTextNameWith(name, wide, false)
}

func credentialTextNameWith(name string, wide, prior bool) bool {
	if len(name) < shortestName {
		return false
	}
	markers := textMarkers
	if prior {
		markers = priorMarkers
	}
	if asciiFieldName(name) {
		return asciiCredentialName(name, wide, markers) || !prior && authSuffix(name)
	}
	return unicodeCredentialName(name, markers, wide, prior)
}

func unicodeCredentialName(name string, markers []string, wide, prior bool) bool {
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
	return hasTextMarker([]byte(separators.Replace(name)), markers) ||
		hasAuthComponent(name, wide) || !prior && strings.HasSuffix(name, authMarker)
}

func asciiFieldName(name string) bool {
	for i := range len(name) {
		if name[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

func asciiCredentialName(name string, wide bool, markers []string) bool {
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
			if hasTextMarker(buf[:], markers) {
				return true
			}
			n = copy(buf[:], buf[n-longestTextMarker+1:])
		}
	}
	return hasTextMarker(buf[:n], markers) || equalAuth(name[component:])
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

func hasTextMarker(joined []byte, markers []string) bool {
	for _, marker := range markers {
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
	start, _ := fieldNameStart(key, false, true, false)
	return start == 0 && credentialTextName(key, true)
}

func credentialBefore(text string, at int) fieldLabel {
	end := len(strings.TrimRight(text[:at], " \t"))
	nameEnd := fieldQuoteStart(text, end)
	member := nameEnd != end
	start, suffix := fieldNameStart(text[:nameEnd], true, member, false)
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
		start:          bareCredentialStart(text[:nameEnd], start, suffix),
		exact:          headerSuffixStart(text[:end], start),
		bareEscapeFold: priorBareEscapeFold(text, at, suffix),
	}
}

func priorBareEscapeFold(text string, at, suffix int) bool {
	if suffix < 0 || text[suffix] != '\\' {
		return false
	}
	start := priorCredentialBefore(text, at).start
	return start >= 0 && text[start] == '\\'
}

func priorCredentialBefore(text string, at int) fieldLabel {
	end := len(strings.TrimRight(text[:at], " \t"))
	nameEnd := fieldQuoteStart(text, end)
	start, _ := fieldNameStart(text[:nameEnd], true, false, true)
	if !credentialTextNameWith(decodeFieldName(text[start:nameEnd], false), false, true) {
		return fieldLabel{start: -1}
	}
	if nameEnd == end {
		return fieldLabel{start: start}
	}
	open := fieldQuoteStart(text, start)
	if open == start {
		return fieldLabel{start: -1}
	}
	return fieldLabel{start: open, quoteWidth: start - open}
}

type fieldLabel struct {
	start, exact, quoteWidth int
	bareEscapeFold           bool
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

func fieldNameStart(text string, escaped, wide, prior bool) (int, int) {
	end, suffix := len(text), -1
	for end > 0 {
		if fieldNameByteFor(text[end-1], wide) {
			end--
			continue
		}
		if escaped && text[end-1] == '\\' {
			runStart, boundary := nameEscapeStart(text, end, wide, prior)
			if runStart < end {
				suffix = max(suffix, boundary)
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

func nameEscapeStart(text string, end int, wide, prior bool) (int, int) {
	r, _ := fieldNameEscape(text[end:], wide)
	if r == 0 || prior && !fieldNameRune(r) {
		return end, -1
	}
	if prior {
		return end - 1, -1
	}
	runStart := len(strings.TrimRight(text[:end], `\`))
	return runStart, bareEscapeBoundary(end, runStart, r)
}

// Bare headers that used to start at the last slash can still carry a secret.
func bareEscapeBoundary(end, runStart int, r rune) int {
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

func fieldNameEscape(text string, wide bool) (rune, int) {
	if text == "" {
		return 0, 0
	}
	if text[0] != 'u' {
		return shortFieldNameEscape(text[0], wide)
	}
	return unicodeFieldNameEscape(text, wide)
}

func shortFieldNameEscape(c byte, wide bool) (rune, int) {
	if wide {
		if i := strings.IndexByte(`t/nrbf"\`, c); i >= 0 {
			r := rune("\t/\n\r\b\f\"\\"[i])
			if keySeparator(r) {
				return r, 1
			}
		}
	}
	return 0, 0
}

func unicodeFieldNameEscape(text string, wide bool) (rune, int) {
	if len(text) < 5 {
		return 0, 0
	}
	value, err := strconv.ParseUint(text[1:5], 16, 16)
	if err != nil || !escapedFieldRune(rune(value), wide) {
		return 0, 0
	}
	return rune(value), 5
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
	r, width := fieldNameEscape(unit, wide)
	rest := unit[width:]
	if !utf16.IsSurrogate(r) {
		return r, rest
	}
	if next := strings.TrimLeft(rest, `\`); len(rest)-len(next) == len(text)-len(unit) {
		low, lowWidth := fieldNameEscape(next, wide)
		if pair := utf16.DecodeRune(r, low); pair != utf8.RuneError {
			return pair, next[lowWidth:]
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
	for at < len(text) && (text[at] == ' ' || text[at] == '\t') {
		at++
	}
	return at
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
