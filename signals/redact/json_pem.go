package redact

import (
	"strings"
)

// jsonPEM follows a private key block across the strings of one JSON
// document, in document order. Redact only sees a BEGIN marker inside its own
// string, so the strings that hold the body would stay. After a BEGIN string
// every later key, string, number and bare value is replaced until a string
// holds the END marker of the same label. An END marker that never comes masks
// to the end of the document: the state does not cross into the next one.
type jsonPEM struct {
	open  bool
	label string
}

// mayHoldEscapedPEM reports text that can hold a marker. A dash is written
// as itself or as \u002d.
func mayHoldEscapedPEM(text string) bool {
	return strings.Contains(text, "----") || strings.Contains(text, `\u002d`) ||
		strings.Contains(text, `\u002D`)
}

// next reports whether the string s is part of a block and moves the state.
func (p *jsonPEM) next(s string) bool {
	if !p.open {
		p.label, p.open = pemOpenIn(s)
		return false
	}
	end, closed := pemEndFrom(s, 0, p.label)
	if closed {
		p.label, p.open = pemOpenIn(s[end:])
	}
	return true
}

// maskPEMStrings returns document text with the tokens inside a private key
// block replaced by the JSON mask, each charged to the budget. The document
// must be valid JSON. Text with no marker is returned as it came.
func (s *jsonSanitizer) maskPEMStrings(text string) string {
	return s.maskPEMTokens(text, nil)
}

func (s *jsonSanitizer) maskPEMTokens(text string, keys map[int]*pemKeyScope) string {
	if !mayHoldEscapedPEM(text) {
		return text
	}
	var out strings.Builder
	var state jsonPEM
	covered, changed, mask := 0, false, ""
	walkJSONTokens(text, func(start, end int) bool {
		if !state.masks(text[start:end]) {
			return true
		}
		if !s.charge(s.maskCost()) {
			return false
		}
		if mask == "" {
			mask = s.r.jsonMask()
		}
		replacement := s.pemKeyMask(keys[start], mask)
		if s.over() {
			return false
		}
		out.WriteString(text[covered:start])
		out.WriteString(replacement)
		covered, changed = end, true
		return true
	})
	if !changed || s.over() {
		return text
	}
	out.WriteString(text[covered:])
	return out.String()
}

// masks reports whether token is inside a block. Brackets never are.
func (p *jsonPEM) masks(token string) bool {
	switch token[0] {
	case '{', '}', '[', ']':
		return false
	case '"':
		return p.next(jsonTokenString(token))
	default:
		return p.open
	}
}
