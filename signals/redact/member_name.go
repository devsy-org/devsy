package redact

import "strings"

// decodeMemberName reads the JSON escapes in the text between the quotes of a
// member name. It is lenient: an escape it does not know stands for the
// character after the backslash and a broken \u escape stays as written, so a
// malformed name is still judged by what a reader sees. The scans of
// fragments and of streams both use it, so they agree on every spelling. The
// work is linear in len(raw), and a stream passes at most memberEscapedKeyMax
// bytes.
func decodeMemberName(raw string) string {
	if !strings.Contains(raw, "\\") {
		return raw
	}
	var out strings.Builder
	out.Grow(len(raw))
	for i := 0; i < len(raw); {
		if raw[i] != '\\' || i+1 == len(raw) {
			out.WriteByte(raw[i])
			i++
			continue
		}
		i += 1 + decodeEscape(&out, raw[i+1:])
	}
	return out.String()
}

// decodeEscape writes the character that the escape at the start of rest
// stands for and returns how many bytes of rest it used.
func decodeEscape(out *strings.Builder, rest string) int {
	if rest[0] == 'u' {
		return decodeUnicodeEscape(out, rest)
	}
	out.WriteByte(simpleEscapeByte(rest[0]))
	return 1
}

func simpleEscapeByte(c byte) byte {
	switch c {
	case 'b':
		return '\b'
	case 'f':
		return '\f'
	case 'n':
		return '\n'
	case 'r':
		return '\r'
	case 't':
		return '\t'
	default:
		return c
	}
}

// decodeUnicodeEscape handles the text after the backslash of a \u escape.
func decodeUnicodeEscape(out *strings.Builder, rest string) int {
	unit, ok := hexUnit(rest[1:])
	if !ok {
		out.WriteString(`\u`)
		return 1
	}
	if low, paired := pairedLow(unit, rest[5:]); paired {
		out.WriteRune(0x10000 + (unit-0xD800)<<10 + (low - 0xDC00))
		return 11
	}
	out.WriteRune(unit)
	return 5
}

// pairedLow reads the low half of a surrogate pair that follows a high half
// in text. A lone half is written as the replacement character by WriteRune.
func pairedLow(high rune, text string) (rune, bool) {
	if high < 0xD800 || high >= 0xDC00 || !strings.HasPrefix(text, `\u`) {
		return 0, false
	}
	low, ok := hexUnit(text[2:])
	return low, ok && low >= 0xDC00 && low <= 0xDFFF
}

// hexUnit reads four hex digits at the start of text.
func hexUnit(text string) (rune, bool) {
	if len(text) < 4 {
		return 0, false
	}
	var value rune
	for i := range 4 {
		digit := hexValue(text[i])
		if digit < 0 {
			return 0, false
		}
		value = value<<4 | digit
	}
	return value, true
}

func isLineBreakByte(c byte) bool {
	return c == '\n' || c == '\r'
}

func hexValue(c byte) rune {
	switch {
	case c >= '0' && c <= '9':
		return rune(c - '0')
	case c >= 'a' && c <= 'f':
		return rune(c-'a') + 10
	case c >= 'A' && c <= 'F':
		return rune(c-'A') + 10
	}
	return -1
}
