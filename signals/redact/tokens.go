package redact

import "strings"

const (
	githubPrefixLen = len("ghp_")
	githubBodyMin   = 36
	githubBodyMax   = 255
	patPrefix       = "github_pat_"
	patBodyMin      = 22
	patBodyMax      = 255
	jwtPrefix       = "eyJ"
	jwtSegmentMin   = 7
	awsKeyLen       = 20
)

type matchSpan struct{ start, end int }

// TokenMatch marks the byte range of a token shape in the original text.
// Use the offsets to mask or count matches. Do not log or store the matched
// text, or the original text alongside the offsets.
type TokenMatch struct{ Start, End int }

// FindTokens returns the token shapes in text, in order and without overlap, as
// the byte ranges Redact masks for them. It returns nil when there are none.
// An empty result does not certify that the text is safe to log. Use Redact
// to mask secrets rather than using FindTokens as a safety check.
//
// The shapes are: ghp_, gho_, ghs_ or ghu_ followed by 36 to 255 letters and
// digits; github_pat_ followed by 22 to 255 letters, digits and underscores;
// a JWT, two segments that each start with eyJ, hold at least 7 letters,
// digits, underscores and hyphens and end at a dot, then a third segment of
// such bytes that may be empty (eyJabcdefg.abcdefgh. is no match, the second
// segment lacks eyJ), and ends before four or more hyphens that open a private
// key BEGIN marker, so the key is its own match; AKIA or ASIA followed by 16
// upper case letters and digits and then no word byte; and a PEM or PGP
// private key block, from the dashes of its BEGIN marker to its END marker, or
// to the end of the text when none follows.
// Every shape but the key block starts at an ASCII word boundary, so ghp_
// inside a longer word is no match. FindTokens scans the raw text and does not
// decode JSON escapes: a token written with \u escapes is not found. A match is
// cut at 255 body bytes for a GitHub token.
//
// Bearer and Basic values, registered values, URL userinfo and credential words
// are not token shapes: other rules mask them and FindTokens does not report
// them. Random-looking text with no such prefix, such as a GUID, a digest, a
// host name or a base64 string, is never a match. A range starts on an ASCII
// byte and ends after one or at the end of text, so it never splits a
// multi-byte character.
//
// The shapes are stable across patch releases. A new shape is added only in a
// minor release, with entries in fixtures/redact/token_shapes.json.
func FindTokens(text string) []TokenMatch {
	return scanTokens(text)
}

// scanTokens finds the token shapes. The Bearer and Basic values are found by
// the text rules.
func scanTokens(text string) []TokenMatch {
	scan := tokenScanner{text: text}
	var matches []TokenMatch
	for i := 0; i < len(text); {
		span, next := scan.at(i)
		if span.end > span.start {
			matches = append(matches, TokenMatch{span.start, span.end})
		}
		i = max(next, i+1)
	}
	return matches
}

// tokenScanner remembers where a failed JWT attempt ended. Every other start
// inside that first segment fails at the same place, so the JWT shape skips
// them; the other shapes still try each byte.
type tokenScanner struct {
	text    string
	jwtSkip int
	// pemNext is the first private key block found at or after pemSeen; a
	// dash before it starts nothing, so the text is searched once per block.
	pemNext matchSpan
	pemSeen int
	pemDone bool
}

// at tries the shapes that can start at text[i]. next is where scanning
// resumes: past a match, or the next byte.
func (s *tokenScanner) at(i int) (span matchSpan, next int) {
	switch s.text[i] {
	case 'g':
		return githubToken(s.text, i)
	case 'e':
		return s.jwt(i)
	case 'A':
		return awsKeyID(s.text, i)
	case '-':
		return s.pem(i)
	}
	return matchSpan{}, i + 1
}

func (s *tokenScanner) pem(i int) (matchSpan, int) {
	if !s.pemDone && i >= s.pemSeen {
		span, found := pemBlock(s.text, i)
		s.pemNext, s.pemSeen, s.pemDone = span, span.start, !found
	}
	if i == s.pemNext.start && s.pemNext.end > i {
		return s.pemNext, s.pemNext.end
	}
	return matchSpan{}, i + 1
}

func (s *tokenScanner) jwt(i int) (matchSpan, int) {
	if i < s.jwtSkip {
		return matchSpan{}, i + 1
	}
	span, next := jwtToken(s.text, i)
	if span.end == span.start && next > i+1 {
		s.jwtSkip = next
		next = i + 1
	}
	return span, next
}

type bodyRule struct {
	in       func(byte) bool
	min, max int
}

func isAlnum(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

func isPATByte(c byte) bool { return isAlnum(c) || c == '_' }

func isSegmentByte(c byte) bool { return isAlnum(c) || c == '_' || c == '-' }

func isUpperDigit(c byte) bool { return c >= '0' && c <= '9' || c >= 'A' && c <= 'Z' }

func runEnd(text string, from int, in func(byte) bool) int {
	for from < len(text) && in(text[from]) {
		from++
	}
	return from
}

// prefixedBody matches a token whose prefix is prefixLen bytes long, then a
// body of between rule.min and rule.max bytes.
func prefixedBody(text string, i, prefixLen int, rule bodyRule) (matchSpan, int) {
	start := i + prefixLen
	end := min(runEnd(text, start, rule.in), start+rule.max)
	if end-start < rule.min {
		return matchSpan{}, i + 1
	}
	return matchSpan{i, end}, end
}

func githubToken(text string, i int) (matchSpan, int) {
	rest := text[i:]
	switch {
	case !wordStart(text, i):
	case strings.HasPrefix(rest, patPrefix):
		return prefixedBody(text, i, len(patPrefix), bodyRule{isPATByte, patBodyMin, patBodyMax})
	case len(rest) > githubPrefixLen && rest[1] == 'h' && strings.IndexByte("pous", rest[2]) >= 0 &&
		rest[3] == '_':
		return prefixedBody(
			text,
			i,
			githubPrefixLen,
			bodyRule{isAlnum, githubBodyMin, githubBodyMax},
		)
	}
	return matchSpan{}, i + 1
}

// jwtToken matches three base64url segments, the first two starting with the
// encoding of an opening brace and quote. A failed start resumes at the end of
// its first segment, which a start inside that segment would share.
func jwtToken(text string, i int) (matchSpan, int) {
	if !wordStart(text, i) {
		return matchSpan{}, i + 1
	}
	headerEnd, ok := jwtSegment(text, i, true)
	if !ok {
		return matchSpan{}, max(headerEnd, i+1)
	}
	payloadEnd, ok := jwtSegment(text, headerEnd+1, true)
	if !ok {
		return matchSpan{}, headerEnd
	}
	end := jwtSignatureEnd(text, payloadEnd+1)
	return matchSpan{i, end}, end
}

// jwtSignatureEnd ends the third segment where a run of four or more hyphens
// leads into the BEGIN marker of a private key: the run belongs to the key, as
// it does to the block scanner, and the key is not part of the token.
func jwtSignatureEnd(text string, from int) int {
	end := from
	for end < len(text) && isSegmentByte(text[end]) {
		if text[end] != '-' {
			end++
			continue
		}
		run := runEnd(text, end, func(c byte) bool { return c == '-' })
		if run-end >= pemDashMin && pemBeginAt(text, run) {
			return end
		}
		end = run
	}
	return end
}

// jwtSegment returns the end of a segment starting at from with the brace and
// quote prefix, and whether a dot follows it.
func jwtSegment(text string, from int, dotted bool) (int, bool) {
	if from > len(text) || !strings.HasPrefix(text[from:], jwtPrefix) {
		return from, false
	}
	end := runEnd(text, from, isSegmentByte)
	ok := end-from >= jwtSegmentMin && (!dotted || end < len(text) && text[end] == '.')
	return end, ok
}

func awsKeyID(text string, i int) (matchSpan, int) {
	end := i + awsKeyLen
	if !wordStart(text, i) || end > len(text) ||
		!strings.HasPrefix(text[i:], "AKIA") && !strings.HasPrefix(text[i:], "ASIA") ||
		runEnd(text[:end], i+4, isUpperDigit) != end || end < len(text) && isWordByte(text[end]) {
		return matchSpan{}, i + 1
	}
	return matchSpan{i, end}, end
}
