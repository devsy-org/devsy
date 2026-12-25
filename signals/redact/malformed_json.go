package redact

import "strings"

// scanMalformedKeys masks the value of each double-quoted credential key
// followed by a colon, after any prefix: a log level, a time stamp, a
// key=value pair or none. The key is judged by its decoded name.
func scanMalformedKeys(text string) []matchSpan {
	var spans []matchSpan
	if !strings.ContainsRune(text, '"') {
		return spans
	}
	for i := 0; i < len(text); {
		if text[i] != '"' {
			i++
			continue
		}
		spans, i = appendMalformedKey(spans, text, matchSpan{i, quotedEnd(text, i, '"')})
	}
	return spans
}

func appendMalformedKey(spans []matchSpan, text string, key matchSpan) ([]matchSpan, int) {
	colon := skipJSONSpace(text, key.end)
	if colon == len(text) || text[colon] != ':' || !decodedCredentialKey(text[key.start:key.end]) {
		return spans, key.end
	}
	start := skipJSONSpace(text, colon+1)
	end := malformedValueEnd(text, start)
	if start == end {
		return spans, key.end
	}
	if text[start] == '"' || text[start] == '\'' {
		end = malformedTrailEnd(text, end)
	}
	return append(spans, matchSpan{start, end}), end
}

// decodedCredentialKey judges a double-quoted key, quotes included, by its
// decoded name.
func decodedCredentialKey(key string) bool {
	return len(key) >= 2 && key[0] == '"' && key[len(key)-1] == '"' &&
		credentialKey(decodeMemberName(key[1:len(key)-1]))
}

func skipJSONSpace(text string, i int) int {
	for i < len(text) && isJSONSpace(text[i]) {
		i++
	}
	return i
}

func malformedValueEnd(text string, start int) int {
	if start == len(text) {
		return start
	}
	switch text[start] {
	case '"', '\'':
		return quotedEnd(text, start, text[start])
	case '{', '[':
		group := deepRecord{depth: 1}
		for i := start + 1; i < len(text); i++ {
			group.feed(text[i])
			if group.depth == 0 {
				return i + 1
			}
		}
		return len(text)
	default:
		return malformedScalarEnd(text, start)
	}
}

func malformedScalarEnd(text string, start int) int {
	end := start
	for end < len(text) && !isJSONSpace(text[end]) && !strings.ContainsRune(",]}", rune(text[end])) {
		end++
	}
	return end
}

// malformedTrailEnd extends the end of a quoted value over text that follows
// it before a delimiter, as in "\\"secret": a string that closed early leaves
// the rest of the value outside it.
func malformedTrailEnd(text string, end int) int {
	if end == len(text) || isJSONSpace(text[end]) || strings.ContainsRune(",]}:", rune(text[end])) {
		return end
	}
	return malformedScalarEnd(text, end)
}
