package redact

import (
	"encoding/json"
	"regexp"
	"strings"
)

type authorizationFold uint8

const (
	noAuthorizationFold authorizationFold = iota
	emptyAuthorizationFold
	activeAuthorizationFold
)

var (
	authorizationSchemeStart = regexp.MustCompile(`(?i)^` + authorizationScheme)
	closedQuotedValue        = regexp.MustCompile(
		`^(?:"(?:[^"\\\r\n]|\\[^\r\n])+"|'(?:[^'\\\r\n]|\\[^\r\n])+')$`,
	)
)

func (f authorizationFold) masks(line string) bool {
	if f == noAuthorizationFold {
		return false
	}
	trimmed := strings.TrimLeft(line, " \t")
	return trimmed != "" && (len(trimmed) != len(line) ||
		(f == emptyAuthorizationFold && authorizationSchemeStart.MatchString(trimmed)))
}

func (s *Stream) foldedRecord(record streamRecord) bool {
	followsCR := s.lastCR
	s.lastCR = record.delimiter == '\r'
	if followsCR && record.delimiter == '\n' && record.contentLength() == 0 {
		return false
	}
	if record.contentLength() > streamLineLimit {
		s.authorization = emptyAuthorizationFold
		return false
	}
	folded := s.authorization.masks(string(record.data))
	s.authorization = authorizationAtEnd(s.base, record.data)
	if folded && s.authorization == noAuthorizationFold {
		s.authorization = activeAuthorizationFold
	}
	return folded
}

// authorizationAtEnd classifies with the stream's own redactor, so a value
// that is the default mask but not the configured one is still a value.
func authorizationAtEnd(redactor *Redactor, line []byte) authorizationFold {
	if json.Valid(line) {
		return noAuthorizationFold
	}
	text := string(line)
	matches := redactor.headerMatches(text)
	if len(matches) == 0 {
		return noAuthorizationFold
	}
	last := matches[len(matches)-1]
	if last[1] < len(text) {
		return noAuthorizationFold
	}
	if endsWithEmptyField(text[last[0]:]) || openQuotedMember(text, last) ||
		schemeMemberIn(text[last[0]:]) {
		return emptyAuthorizationFold
	}
	if closedQuotedMember(text, last) {
		return noAuthorizationFold
	}
	return activeAuthorizationFold
}

// closedQuotedMember reports a member match, not a header, whose value is one
// complete quoted string. Such a member ends with its value, so the next
// indented line is a separate record.
func closedQuotedMember(text string, match []int) bool {
	if c := text[match[0]]; c != '"' && c != '\'' && c != '\\' {
		return false
	}
	return closedQuotedValue.MatchString(text[match[3]:match[1]])
}

// openQuotedMember reports a member match, not a header, whose quoted value
// has no closing quote on the line, so the next lines are inside the string.
func openQuotedMember(text string, match []int) bool {
	if c := text[match[0]]; c != '"' && c != '\'' && c != '\\' {
		return false
	}
	value := text[match[3]:match[1]]
	return openQuotedValue(value)
}

func (s *Stream) maskFoldedRecord(line []byte) string {
	if json.Valid(line) {
		return s.base.jsonMask()
	}
	return s.base.Mask()
}
