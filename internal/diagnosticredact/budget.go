package diagnosticredact

import (
	"strings"
	"unicode/utf8"
)

type parseAllowance struct {
	remaining int
}

func (b *parseAllowance) take(bytes int) bool {
	if bytes > b.remaining {
		b.remaining = 0
		return false
	}
	b.remaining -= bytes
	return true
}

func (b *parseAllowance) empty() bool {
	return b.remaining == 0
}

const (
	// The pinned sanitizer validates once, decodes once and can walk tokens
	// twice. Allow for rescanning and unquoting strings in each walk.
	sharedScalarPasses    = 8
	sharedContainerPasses = 12
	// The extra token walk uses compact, HTML-unescaped JSON. With valid
	// UTF-8, only U+2028 and U+2029 can double in width.
	unescapedJSONPasses = 8
	decoderPasses       = 2
	objectDecodePasses  = 3
)

func sharedParseCharge(value string) int {
	text := strings.Trim(value, " \t\r\n")
	if !mightParseJSON(text) {
		return 0
	}
	if len(value) > maxStructuredParseBytes || !utf8.ValidString(text) {
		return maxStructuredParseBytes + 1
	}
	passes := sharedParsePasses(text)
	if len(value) > maxStructuredParseBytes/passes {
		return maxStructuredParseBytes + 1
	}
	return len(value) * passes
}

func sharedParsePasses(text string) int {
	if !strings.ContainsRune(`{["`, rune(text[0])) {
		return sharedScalarPasses
	}
	passes, depth := sharedContainerPasses, 2
	// Decoding strings cannot grow them, and strings at each layer are
	// disjoint. Further layers need escaped quotes or Unicode escapes.
	unicodeEscapes := strings.Contains(text, `\u`)
	if unicodeEscapes || strings.Contains(text, `\"`) {
		depth += strings.Count(text, `\`)
	}
	if unicodeEscapes {
		passes += unescapedJSONPasses
	}
	return passes * depth
}

func mightParseJSON(text string) bool {
	if text == "" {
		return false
	}
	return strings.ContainsRune(`{["-0123456789`, rune(text[0])) ||
		text == "null" || text == "true" || text == "false"
}
