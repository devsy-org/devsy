package redact

import (
	"regexp"
	"strings"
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
	fieldCase       = strings.NewReplacer("\u017f", "S", "\u212a", "K")
	textMarkers     = credentialTextMarkers()
	quotedValue     = regexp.MustCompile(
		`^(?:"(?:[^"\\\r\n]|\\[^\r\n])*"|'(?:[^'\\\r\n]|\\[^\r\n])*')`,
	)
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
	// Keep the two non-ASCII folds that the old case-insensitive patterns accepted.
	if strings.ContainsAny(name, "\u017f\u212a") {
		name = fieldCase.Replace(name)
	}
	name = strings.ToUpper(name)
	joined := fieldSeparators.Replace(name)
	for _, marker := range textMarkers {
		if strings.Contains(joined, marker) {
			return true
		}
	}
	return hasAuthComponent(name)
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
	return fieldNameStart(key, len(key)) == 0 && credentialTextName(key)
}

// Scan from delimiters so an identifier or a backslash run is never retried at every byte.
func fieldStarts(text string, quoted bool) [][]int {
	var matches [][]int
	for from := 0; from < len(text); {
		i := strings.IndexAny(text[from:], ":=")
		if i < 0 {
			break
		}
		at := from + i
		start, member := credentialBefore(text, at)
		if start < from || member != quoted {
			from = at + 1
			continue
		}
		value := skipFieldSpace(text, at+1)
		end := framedFieldEnd(text, value, quoted)
		matches = append(matches, []int{start, end, start, value})
		from = end
	}
	return matches
}

func credentialBefore(text string, at int) (int, bool) {
	end := len(strings.TrimRight(text[:at], " \t"))
	if end == 0 {
		return -1, false
	}
	nameEnd := fieldQuoteStart(text, end)
	start := fieldNameStart(text, nameEnd)
	member := nameEnd != end
	open := fieldQuoteStart(text, start)
	if (member && open == start) || !credentialTextName(text[start:nameEnd]) {
		return -1, false
	}
	if member {
		return open, true
	}
	return start, false
}

func fieldQuoteStart(text string, end int) int {
	if end == 0 {
		return end
	}
	switch text[end-1] {
	case '"':
		return len(strings.TrimRight(text[:end-1], `\`))
	case '\'':
		return end - 1
	default:
		return end
	}
}

func fieldNameStart(text string, end int) int {
	for end > 0 {
		switch {
		case fieldNameByte(text[end-1]):
			end--
		case strings.HasSuffix(text[:end], "\u212a"):
			end -= len("\u212a")
		case strings.HasSuffix(text[:end], "\u017f"):
			end -= len("\u017f")
		default:
			return end
		}
	}
	return end
}

func fieldNameByte(b byte) bool {
	return b|32 >= 'a' && b|32 <= 'z' || b >= '0' && b <= '9' || fieldSeparator(rune(b))
}

func skipFieldSpace(text string, at int) int {
	return len(text) - len(strings.TrimLeft(text[at:], " \t"))
}

func framedFieldEnd(text string, start int, quoted bool) int {
	if !quoted || start == len(text) || (text[start] != '"' && text[start] != '\'') {
		return start
	}
	if match := quotedValue.FindStringIndex(text[start:]); match != nil {
		return start + match[1]
	}
	return start
}
