package redact

import (
	"encoding/json"
	"regexp"
	"strings"
)

type authorizationFold uint8

const (
	noAuthorizationFold authorizationFold = iota
	activeAuthorizationFold
	emptyAuthorizationFold
)

var authorizationSchemeStart = regexp.MustCompile(`(?i)^` + authorizationScheme)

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
	text := string(record.data)
	var next authorizationFold
	if !json.Valid(record.data) {
		next = s.base.scanFieldSpans(text, nil)
	}
	return s.authorization.advance(text, next)
}

func (f *authorizationFold) advance(text string, next authorizationFold) bool {
	folded := f.masks(text)
	if folded && next == noAuthorizationFold {
		next = activeAuthorizationFold
	}
	*f = next
	return folded
}

func (f authorizationFold) masksPrefix(before, after string) bool {
	return f != noAuthorizationFold && f.masks(before+after)
}

func (s *Stream) maskFoldedRecord(line []byte) string {
	if json.Valid(line) {
		return s.base.jsonMask()
	}
	return s.base.Mask()
}
