package redact

import (
	"slices"
	"strings"
)

// credentialKey matches key against the shared word table, with case and the
// separators - _ . and space removed.
func credentialKey(key string) bool {
	normalized := normalizeKey(key)
	if slices.Contains(wordTable.exactKeys, normalized) {
		return true
	}
	if slices.ContainsFunc(wordTable.keyMarkers, func(marker string) bool {
		return strings.Contains(normalized, marker)
	}) {
		return true
	}
	return slices.ContainsFunc(wordTable.segmentKeys, func(word string) bool {
		return strings.Contains(normalized, word) && segmentWord(key, word)
	})
}

// segmentWord reports whether word is a whole segment of key, or ends one,
// ignoring case and a run of digits at the end of the segment (psk2). Segments
// split at the separators alone first, so pSk and PsK match, and then also at
// camelCase boundaries: a lower case letter or digit before an upper case one,
// and the last capital of a run before a capital that starts a lower case word.
func segmentWord(key, word string) bool {
	return segmentsEndWith(key, word, false) || segmentsEndWith(key, word, true)
}

func segmentsEndWith(key, word string, camel bool) bool {
	start := 0
	for i := 0; i <= len(key); i++ {
		if i < len(key) && !segmentEnds(key, i, camel) {
			continue
		}
		segment := key[start:i]
		if i < len(key) && isKeySeparator(key[i]) {
			start = i + 1
		} else {
			start = i
		}
		if strings.HasSuffix(strings.TrimRight(asciiLower(segment), "0123456789"), word) {
			return true
		}
	}
	return false
}

// segmentEnds reports a segment boundary just before key[i].
func segmentEnds(key string, i int, camel bool) bool {
	switch c := key[i]; {
	case isKeySeparator(c):
		return true
	case !camel, i == 0 || !isUpperASCII(c) || isKeySeparator(key[i-1]):
		return false
	case !isUpperASCII(key[i-1]):
		return true
	}
	return i+1 < len(key) && isLowerASCII(key[i+1])
}

func isUpperASCII(c byte) bool { return c >= 'A' && c <= 'Z' }

func isLowerASCII(c byte) bool { return c >= 'a' && c <= 'z' }

// flagWord matches key against the words that mark a credential only as the
// name of a --flag, because as a variable or member name they are ordinary.
func flagWord(key string) bool {
	return slices.Contains(wordTable.flagKeys, normalizeKey(key))
}

func normalizeKey(key string) string {
	var out strings.Builder
	out.Grow(len(key))
	for i := range len(key) {
		if !isKeySeparator(key[i]) {
			out.WriteByte(lowerASCII(key[i]))
		}
	}
	return out.String()
}

func isKeySeparator(c byte) bool {
	return c == '-' || c == '_' || c == '.' || c == ' '
}

func lowerASCII(c byte) byte {
	if c >= 'A' && c <= 'Z' {
		return c + 'a' - 'A'
	}
	return c
}

func asciiLower(text string) string {
	for i := range len(text) {
		if c := text[i]; lowerASCII(c) != c {
			out := []byte(text)
			for j := i; j < len(out); j++ {
				out[j] = lowerASCII(out[j])
			}
			return string(out)
		}
	}
	return text
}
