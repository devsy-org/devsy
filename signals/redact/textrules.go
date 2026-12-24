package redact

import (
	"encoding/base64"
	"math"
	"slices"
	"strings"
)

// textSpans collects every byte range to mask. Rules see the original text
// and their ranges are merged, so one rule cannot hide another's match.
func (r *Redactor) textSpans(value string) []matchSpan {
	spans := r.registeredSpans(value)
	flags := ruleFlags{}
	if r != nil {
		flags = ruleFlags{folded: r.foldedHeaders}
	}
	spans = append(spans, scanRuleSpans(value, flags)...)
	spans = append(spans, scanMalformedKeys(value)...)
	for _, match := range scanTokens(value) {
		spans = append(spans, matchSpan{match.Start, match.End})
	}
	slices.SortFunc(spans, func(a, b matchSpan) int { return a.start - b.start })
	return spans
}

type ruleFlags struct {
	folded bool
}

func (r *Redactor) registeredSpans(value string) []matchSpan {
	var spans []matchSpan
	for i, length := range r.matchLengths(value, len(value)) {
		if length > 0 {
			spans = append(spans, matchSpan{i, i + length})
		}
	}
	return spans
}

type headerMatch struct{ prefixEnd, end int }

func decodesToUserPassword(encoded string) bool {
	encoded = strings.TrimRight(encoded, "=")
	for _, enc := range []*base64.Encoding{base64.RawStdEncoding, base64.RawURLEncoding} {
		if decoded, err := enc.DecodeString(encoded); err == nil &&
			strings.Contains(string(decoded), ":") {
			return true
		}
	}
	return false
}

// hasScheme reports a scheme name ending prefix: a run of scheme bytes with a
// letter in it, since a scheme starts at its first letter.
func hasScheme(prefix string) bool {
	letter := false
	for i := len(prefix) - 1; i >= 0 && isSchemeByte(prefix[i]); i-- {
		letter = letter || isLetter(prefix[i])
	}
	return letter
}

func isSchemeByte(c byte) bool {
	return isLetter(c) || c >= '0' && c <= '9' || c == '+' || c == '.' || c == '-'
}

func isLetter(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func allDigits(text string) bool {
	for i := range len(text) {
		if text[i] < '0' || text[i] > '9' {
			return false
		}
	}
	return true
}

// dsnToken tracks the user:password token that the anchors of one run of
// non-break bytes share, so a long run is scanned once.
type dsnToken struct {
	anchor, start int
	colon         bool
}

// scanSchemelessDSN masks the userinfo of user:password@proto(address), the
// Go SQL driver form, which has no scheme:// to find.
func scanSchemelessDSN(text string) []matchSpan {
	var spans []matchSpan
	prev := dsnToken{anchor: -1}
	for from := 0; ; {
		n := strings.IndexByte(text[from:], '@')
		if n < 0 {
			return spans
		}
		at := from + n
		from = at + 1
		if !protocolParenAfter(text, at+1) {
			continue
		}
		prev = dsnTokenAt(text, at, prev)
		if !prev.colon || prev.start >= at {
			continue
		}
		// The pattern is greedy: the last anchor of a run ends the one match.
		if n := len(spans); n > 0 && spans[n-1].start == prev.start {
			spans[n-1].end = at
		} else {
			spans = append(spans, matchSpan{prev.start, at})
		}
	}
}

func dsnTokenAt(text string, at int, prev dsnToken) dsnToken {
	floor := max(prev.anchor, 0)
	token := dsnToken{anchor: at, start: at}
	for token.start > floor && !isDSNBreak(text[token.start-1]) {
		token.start--
		token.colon = token.colon || text[token.start] == ':'
	}
	if token.start == floor && prev.anchor >= 0 {
		token.start = prev.start
		token.colon = token.colon || prev.colon
	}
	return token
}

func isDSNBreak(c byte) bool {
	return isRegexSpace(c) || c == '"' || c == '\'' || c == '<' || c == '>'
}

// protocolParenAfter reports a protocol name and an opening parenthesis at p.
func protocolParenAfter(text string, p int) bool {
	if p >= len(text) || !isLetter(text[p]) {
		return false
	}
	for p < len(text) && (isLetter(text[p]) || text[p] >= '0' && text[p] <= '9') {
		p++
	}
	return p < len(text) && text[p] == '('
}

func applySpans(value string, spans []matchSpan, mask string) string {
	if len(spans) == 0 {
		return value
	}
	var result strings.Builder
	result.Grow(appliedLen(value, spans, len(mask)))
	covered := 0
	for _, span := range spans {
		if span.start >= covered {
			result.WriteString(value[covered:span.start])
			result.WriteString(mask)
		}
		covered = max(covered, span.end)
	}
	result.WriteString(value[covered:])
	return result.String()
}

func appliedLen(value string, spans []matchSpan, maskLen int) int {
	if maskLen > 0 && len(spans) > (math.MaxInt-len(value))/maskLen {
		return 0
	}
	size, covered := 0, 0
	for _, span := range spans {
		if span.start >= covered {
			size += span.start - covered + maskLen
		}
		covered = max(covered, span.end)
	}
	return size + (len(value) - covered)
}
