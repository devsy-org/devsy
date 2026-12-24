package redact

import (
	"strings"
	"time"
)

const (
	tokenWord = "token"
	// minTokenWordBytes is the shortest value the bare word token masks. With
	// a letter and a digit required too, prose such as "token provider" and
	// ids such as "token 12345678" stay readable.
	minTokenWordBytes = 8
)

// scanSecretSetValues masks the value of --value on a line that holds
// "secret set", in both the "--value V" and "--value=V" forms. A bare --value
// elsewhere is an ordinary flag and is left alone. The positional form
// "secret set NAME V" is not masked: it also matches prose such as "retry
// secret set or use env delete".
func scanSecretSetValues(text, lower string) []matchSpan {
	var spans []matchSpan
	consumed := 0
	for _, i := range sortedHits(lower, []string{"secret"}) {
		if i < consumed || !wordStart(text, i) {
			continue
		}
		setEnd, ok := secretSetEnd(lower, i)
		if !ok {
			continue
		}
		consumed = lineEnd(text, setEnd)
		spans = append(spans, secretSetFlagSpans(text[:consumed], setEnd)...)
	}
	return spans
}

// secretSetEnd matches "secret", blanks and "set" as whole words and returns
// the end of "set".
func secretSetEnd(lower string, i int) (int, bool) {
	p := i + len("secret")
	q := skipBlanks(lower, p)
	if q == p || !strings.HasPrefix(lower[q:], "set") {
		return 0, false
	}
	end := q + len("set")
	return end, end == len(lower) || !isWordByte(lower[end])
}

// secretSetFlagSpans finds each --value flag between from and the end of text.
func secretSetFlagSpans(text string, from int) []matchSpan {
	var spans []matchSpan
	floor := from
	for from < len(text) {
		i := nextValueFlag(text, from)
		if i < 0 {
			break
		}
		from = i + len(secretValueFlag)
		if i > floor && isKeyByte(text[i-1]) {
			continue
		}
		start, ok := valueFlagStart(text, from)
		if !ok {
			continue
		}
		if end := secretValueEnd(text, start); end > start {
			spans = append(spans, matchSpan{start, end})
			from = end
		}
	}
	return spans
}

const secretValueFlag = "--value"

func nextValueFlag(text string, from int) int {
	for from <= len(text)-len(secretValueFlag) {
		n := strings.IndexByte(text[from:], '-')
		if n < 0 {
			break
		}
		i := from + n
		end := i + len(secretValueFlag)
		if end <= len(text) && strings.EqualFold(text[i:end], secretValueFlag) {
			return i
		}
		from = i + 1
	}
	return -1
}

// valueFlagStart is where the value begins after a --value that ends at p:
// right after =, or after blanks and not at another flag.
func valueFlagStart(text string, p int) (int, bool) {
	if p < len(text) && text[p] == '=' {
		return p + 1, true
	}
	q := skipBlanks(text, p)
	return q, flagHasValue(text, p, q)
}

// scanTokenWordValues masks the value after the bare word "token" when it has
// the shape of a credential: see tokenValueShape. A value in single or double
// quotes is masked without the quotes.
func scanTokenWordValues(text, lower string) []matchSpan {
	var spans []matchSpan
	var quotes tokenQuotes
	consumed := 0
	for _, i := range sortedHits(lower, []string{tokenWord}) {
		if i < consumed || !wordStart(text, i) {
			continue
		}
		start := skipBlanks(text, i+len(tokenWord))
		if start == i+len(tokenWord) {
			continue
		}
		if span, ok := quotes.valueAt(text, start); ok {
			spans = append(spans, span)
			consumed = span.end
		}
	}
	return spans
}

// tokenValueShape accepts a value of minTokenWordBytes or more that holds a
// letter and a digit and is not a date or a time stamp. Digits alone, such as
// a count or an id, and "2024-11-25T10:00:00Z" stay readable.
func tokenValueShape(value string) bool {
	if len(value) < minTokenWordBytes || !hasLetter(value) || !hasDigit(value) {
		return false
	}
	return !looksLikeDate(value)
}

func looksLikeDate(value string) bool {
	return hasDatePrefix(value) || isTimestamp(value)
}

func hasLetter(text string) bool {
	for i := range len(text) {
		if isLetter(text[i]) {
			return true
		}
	}
	return false
}

func hasDigit(text string) bool {
	return strings.ContainsAny(text, "0123456789")
}

// hasDatePrefix reports four digits and a dash or slash at the start.
func hasDatePrefix(text string) bool {
	return len(text) > 4 && allDigits(text[:4]) && (text[4] == '-' || text[4] == '/')
}

// maxTimestampBytes is longer than any RFC 3339 time stamp with fractions.
const maxTimestampBytes = 64

func isTimestamp(text string) bool {
	if len(text) > maxTimestampBytes {
		return false
	}
	_, err := time.Parse(time.RFC3339, text)
	return err == nil
}
