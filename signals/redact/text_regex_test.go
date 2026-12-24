package redact

import (
	"regexp"
	"strings"
	"time"
)

const (
	headerStart         = `(?i)\b((?:(?:proxy-)?authorization|(?:set-)?cookie2?|x-api-key)[ \t\v\f]*[:=][ \t\v\f]*)`
	lineBreak           = `(?:\r\n|\r|\n)`
	authorizationScheme = `(?:basic|bearer)\b`
	keyByte             = `[A-Za-z0-9_.-]`
	quotedPart          = `(?:[^"\\\r\n]|\\[^\r\n])*\\?"?`
	singlePart          = `(?:[^'\\\r\n]|\\[^\r\n])*\\?'?`
	secretText          = `"` + quotedPart + `|'` + singlePart + `|[^\s\v&]+`
	flagText            = `"` + quotedPart + `|'` + singlePart + `|[^\s\v&][^\s\v&]*`
)

var (
	urlPattern    = regexp.MustCompile(`([a-z][a-z0-9+.-]*://)[^\r\n]*@`)
	headerPattern = regexp.MustCompile(strings.TrimPrefix(headerStart, "(?i)") + `[^\r\n]*`)

	foldedHeaderPattern = regexp.MustCompile(
		strings.TrimPrefix(
			headerStart,
			"(?i)",
		) + `(?:` + lineBreak + `[ \t\v\f]*` + authorizationScheme + `)?[^\r\n]*` +
			`(?:` + lineBreak + `[ \t\v\f]+[^\r\n]*)*`,
	)
	keyValuePattern = regexp.MustCompile(
		`(` + keyByte + `+)["']?[ \t\v\f]*(?::=|[:=])[ \t\v\f]*(` + secretText + `)`,
	)
	quotedKeyPattern = regexp.MustCompile(
		`(?:"([A-Za-z0-9_. -]{0,64})"|'([A-Za-z0-9_. -]{0,64})')[ \t\v\f]*(?::=|[:=])[ \t\v\f]*(` + secretText + `)`,
	)
	// flagWordPattern is a word written as a flag, which is no value after a
	// credential flag: --long-name, -v, a lone dash, with an optional =text.
	flagWordPattern = regexp.MustCompile(
		`^(?:-|--[A-Za-z][A-Za-z0-9_.-]*(?:=.*)?|-[A-Za-z](?:=.*)?)$`,
	)
	credentialFlagNamePattern = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_.-]*$`)
	flagPattern               = regexp.MustCompile(
		`(?:^|[^A-Za-z0-9_.-])-(-?)(` + keyByte + `+)(?:[ \t\v\f]+(` + flagText + `)|=(` + secretText + `))`,
	)
	secretSetPattern     = regexp.MustCompile(`\bsecret[ \t\v\f]+set\b`)
	secretSetFlagPattern = regexp.MustCompile(
		`(?:^|[^A-Za-z0-9_.-])(?i:--value)(?:=(` + secretText + `)|[ \t\v\f]+(` + flagText + `))`,
	)
	tokenWordStart   = regexp.MustCompile(`\btoken`)
	tokenWordPattern = regexp.MustCompile(
		`^token[ \t\v\f]+(?:"((?:[^"\\\r\n]|\\[^\r\n])*)|'((?:[^'\\\r\n]|\\[^\r\n])*)|([^\s\v"',;&]+))`,
	)
	letterPattern   = regexp.MustCompile(`[A-Za-z]`)
	digitPattern    = regexp.MustCompile(`[0-9]`)
	datePrefixRegex = regexp.MustCompile(`^[0-9]{4}[-/]`)
	dsnPattern      = regexp.MustCompile(`([^\s\v"'<>]*:[^\s\v"'<>]*)@[A-Za-z][A-Za-z0-9]*\(`)
	bearerPattern   = regexp.MustCompile(
		`^bearer(?:[ \t\v\f]*:[ \t\v\f]*|[ \t\v\f]+)([^\s\v"',;&]+)`,
	)
	basicPattern    = regexp.MustCompile(`^basic[ \t\v\f]+([A-Za-z0-9+/_-]+={0,2})`)
	basicWordStart  = regexp.MustCompile(`\bbasic`)
	bearerWordStart = regexp.MustCompile(`\bbearer`)
	shapePattern    = regexp.MustCompile(`\b(?:dvsy|sess)_[\w-]{8,}`)
)

func regexRuleSpans(value string, flags ruleFlags) []matchSpan {
	var spans []matchSpan
	for _, m := range regexHeaderMatches(value, flags.folded) {
		if m.prefixEnd < m.end {
			spans = append(spans, matchSpan{m.prefixEnd, m.end})
		}
	}
	spans = append(spans, regexUserinfoSpans(value)...)
	keyed := append(
		credentialMatchSpans(keyValuePattern, value, credentialKey),
		regexQuotedKeySpans(value)...)
	for i, span := range keyed {
		keyed[i].end = extendEarlyClose(value, span.start, span.end)
	}
	spans = append(spans, consumeInOrder(keyed)...)
	spans = append(spans, regexFlagSpans(value)...)
	spans = append(spans, regexSecretSetSpans(value)...)
	spans = append(spans, regexTokenWordSpans(value)...)
	spans = append(spans, submatchSpans(dsnPattern, value)...)
	spans = append(spans, bearerSpans(value)...)
	spans = append(spans, basicSpans(value)...)
	for _, loc := range shapePattern.FindAllStringIndex(value, -1) {
		spans = append(spans, matchSpan{loc[0], loc[1]})
	}
	return spans
}

func regexHeaderMatches(value string, folded bool) []headerMatch {
	pattern := headerPattern
	if folded {
		pattern = foldedHeaderPattern
	}
	var matches []headerMatch
	for _, m := range pattern.FindAllStringSubmatchIndex(asciiLower(value), -1) {
		matches = append(matches, headerMatch{prefixEnd: m[3], end: m[1]})
	}
	return matches
}

// submatchSpans masks the first group of each match.
func submatchSpans(pattern *regexp.Regexp, value string) []matchSpan {
	var spans []matchSpan
	for _, m := range pattern.FindAllStringSubmatchIndex(value, -1) {
		if m[3] > m[2] {
			spans = append(spans, matchSpan{m[2], m[3]})
		}
	}
	return spans
}

// credentialMatchSpans masks the value group of each match whose key group is a
// credential word. A match that is not one is retried from the next byte, so
// it cannot hide a key inside its value.
func credentialMatchSpans(
	pattern *regexp.Regexp,
	value string,
	isKey func(string) bool,
) []matchSpan {
	var spans []matchSpan
	for pos := 0; pos < len(value); {
		m := pattern.FindStringSubmatchIndex(value[pos:])
		if m == nil {
			break
		}
		if !isKey(value[pos+m[2] : pos+m[3]]) {
			// A key is the whole run of key bytes. Retrying one byte on would
			// read its suffixes, so OAuth would match as Auth.
			pos += max(m[3], m[0]+1)
			continue
		}
		spans = append(spans, matchSpan{pos + m[4], pos + m[5]})
		pos += m[1]
	}
	return spans
}

// consumeInOrder keeps the value spans of keys read from left to right: a
// masked value is consumed, so no key inside it is read again, and the same
// span found by both key patterns counts once.
func consumeInOrder(spans []matchSpan) []matchSpan {
	spans = sortedSpans(spans)
	var kept []matchSpan
	consumed := 0
	for _, span := range spans {
		if span.start-1 < consumed {
			continue
		}
		kept = append(kept, span)
		consumed = span.end
	}
	return kept
}

// regexQuotedKeySpans masks the value after a quoted key of up to 64 bytes
// whose whole text is a credential word, such as "api key".
func regexQuotedKeySpans(value string) []matchSpan {
	var spans []matchSpan
	for pos := 0; pos < len(value); {
		m := quotedKeyPattern.FindStringSubmatchIndex(value[pos:])
		if m == nil {
			break
		}
		key := value[pos+max(m[2], m[4]) : pos+max(m[3], m[5])]
		if !strings.Contains(key, " ") || !credentialKey(key) {
			pos += m[0] + 1
			continue
		}
		spans = append(spans, matchSpan{pos + m[6], pos + m[7]})
		pos += m[1]
	}
	return spans
}

// flagValueIsFlag reports that the word at the start of text is written as a
// flag, so it is not the value of the credential flag before it.
func flagValueIsFlag(text string) bool {
	end := strings.IndexAny(text, " \t\r\n\v\f")
	if end < 0 {
		end = len(text)
	}
	word := text[:end]
	if flagWordPattern.MatchString(word) {
		return true
	}
	if !strings.HasPrefix(word, "-") || strings.HasPrefix(word, "--") {
		return false
	}
	name, _, _ := strings.Cut(word[1:], "=")
	return credentialFlagNamePattern.MatchString(name) && (credentialKey(name) || flagWord(name))
}

// flagMatchApplies reports whether a flag name takes the value after it: a
// credential word or flag word after blanks, or a flag word after =.
func flagMatchApplies(key string, equals bool) bool {
	if equals {
		return flagWord(key) && !credentialKey(key)
	}
	return credentialKey(key) || flagWord(key)
}

// regexFlagSpans masks the value of a --flag or -flag whose name is a credential word,
// or a flag word written as --word value or --word=value. A credential word
// with = is left to the key rule.
func regexFlagSpans(value string) []matchSpan {
	var spans []matchSpan
	for pos := 0; pos < len(value); {
		m := flagPattern.FindStringSubmatchIndex(value[pos:])
		if m == nil {
			break
		}
		key := value[pos+m[4] : pos+m[5]]
		singleDash := m[2] == m[3]
		if singleDash && !isLetter(key[0]) || !flagMatchApplies(key, m[8] >= 0) {
			pos += m[0] + 1
			continue
		}
		start, end := pos+max(m[6], m[8]), pos+max(m[7], m[9])
		if m[6] >= 0 && flagValueIsFlag(value[start:]) {
			pos += m[0] + 1
			continue
		}
		spans = append(spans, matchSpan{start, end})
		pos += m[1]
	}
	return spans
}

// regexSecretSetSpans applies the --value pattern to the rest
// of each line that holds "secret set". Later matches on a line already
// searched are skipped.
func regexSecretSetSpans(value string) []matchSpan {
	var spans []matchSpan
	consumed := 0
	for _, loc := range secretSetPattern.FindAllStringIndex(asciiLower(value), -1) {
		if loc[0] < consumed {
			continue
		}
		consumed = lineEnd(value, loc[1])
		rest := value[loc[1]:consumed]
		for pos := 0; pos < len(rest); {
			m := secretSetFlagPattern.FindStringSubmatchIndex(rest[pos:])
			if m == nil {
				break
			}
			group := max(m[2], m[4])
			if m[4] >= 0 && flagValueIsFlag(rest[pos+m[4]:]) {
				pos += m[0] + 1
				continue
			}
			spans = append(spans, matchSpan{loc[1] + pos + group, loc[1] + pos + max(m[3], m[5])})
			pos += m[1]
		}
	}
	return spans
}

// regexTokenWordSpans masks a value after the word token that has 8 or more
// bytes, a letter and a digit, and is no date or RFC 3339 time stamp. A
// candidate that fails the shape check does not consume text.
func regexTokenWordSpans(value string) []matchSpan {
	lower := asciiLower(value)
	var spans []matchSpan
	consumed := 0
	for _, loc := range tokenWordStart.FindAllStringIndex(lower, -1) {
		m := tokenWordPattern.FindStringSubmatchIndex(lower[loc[0]:])
		if loc[0] < consumed || m == nil {
			continue
		}
		group := 2
		for m[group] < 0 {
			group += 2
		}
		start, end := loc[0]+m[group], loc[0]+m[group+1]
		if regexTokenShape(value[start:end]) {
			spans = append(spans, matchSpan{start, end})
			consumed = end
		}
	}
	return spans
}

func regexTokenShape(value string) bool {
	if len(value) < 8 || !letterPattern.MatchString(value) || !digitPattern.MatchString(value) ||
		datePrefixRegex.MatchString(value) {
		return false
	}
	_, err := time.Parse(time.RFC3339, value)
	return err != nil
}

// basicSpans masks only credentials that decode to user:password so prose
// such as "basic validation" stays readable.
// A word that does not decode does not use up the text, so a scheme word
// after it still reads its own value.
func basicSpans(value string) []matchSpan {
	lower := asciiLower(value)
	var spans []matchSpan
	consumed := 0
	for _, loc := range basicWordStart.FindAllStringIndex(lower, -1) {
		m := basicPattern.FindStringSubmatchIndex(lower[loc[0]:])
		if loc[0] < consumed || m == nil {
			continue
		}
		start, end := loc[0]+m[2], loc[0]+m[3]
		if decodesToUserPassword(value[start:end]) {
			spans = append(spans, matchSpan{start, end})
			consumed = end
		}
	}
	return spans
}

// bearerSpans masks the value after each bearer word. A value that is a
// scheme word is not consumed.
func bearerSpans(value string) []matchSpan {
	lower := asciiLower(value)
	var spans []matchSpan
	consumed := 0
	for _, loc := range bearerWordStart.FindAllStringIndex(lower, -1) {
		m := bearerPattern.FindStringSubmatchIndex(lower[loc[0]:])
		if loc[0] < consumed || m == nil {
			continue
		}
		start, end := loc[0]+m[2], loc[0]+m[3]
		spans = append(spans, matchSpan{start, end})
		consumed = end
		if word := lower[start:end]; word == basicWord || word == bearerWord {
			consumed = start
		}
	}
	return spans
}

func regexUserinfoSpans(value string) []matchSpan {
	var spans []matchSpan
	for _, m := range urlPattern.FindAllStringSubmatchIndex(asciiLower(value), -1) {
		if m[3] < m[1]-1 {
			spans = append(spans, matchSpan{m[3], m[1] - 1})
		}
	}
	return spans
}
