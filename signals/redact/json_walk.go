package redact

import (
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// walkJSONTokens calls visit with the byte range of each token of a valid JSON
// document, in order: a bracket, a string with its quotes or a bare value. It
// stops when visit returns false. It allocates nothing, where json.Decoder.Token
// allocates for each token.
func walkJSONTokens(text string, visit func(start, end int) bool) {
	for i := 0; i < len(text); {
		c := text[i]
		if c == ',' || c == ':' || isJSONSpace(c) {
			i++
			continue
		}
		end := jsonTokenEnd(text, i)
		if !visit(i, end) {
			return
		}
		i = end
	}
}

func jsonTokenEnd(text string, start int) int {
	switch text[start] {
	case '{', '}', '[', ']':
		return start + 1
	case '"':
		return jsonStringEnd(text, start)
	}
	end := start
	for end < len(text) && !isJSONSpace(text[end]) && !strings.ContainsRune(",:]}", rune(text[end])) {
		end++
	}
	return end
}

func jsonStringEnd(text string, start int) int {
	for i := start + 1; i < len(text); i++ {
		switch text[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(text)
}

// jsonTokenString is the value of a string token, quotes included.
func jsonTokenString(token string) string {
	body := token[1 : len(token)-1]
	if !strings.Contains(body, `\`) && utf8.ValidString(body) {
		return body
	}
	var decoded string
	_ = json.Unmarshal([]byte(token), &decoded)
	return decoded
}
