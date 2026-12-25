package redact

import (
	"bytes"
	"encoding/json"
	"strings"
)

type headerFold struct {
	lastCR bool
	state  headerFoldState
}

type headerFoldState uint8

const (
	noFold headerFoldState = iota
	activeFold
	emptyFold
)

func (f *headerFold) advance(data []byte, delimiter byte, length int64) bool {
	followsCR := f.lastCR
	f.lastCR = delimiter == '\r'
	if followsCR && delimiter == '\n' && length == 0 {
		return false
	}
	if length > streamLineLimit {
		f.state = emptyFold
		return false
	}
	text := string(data)
	masked := f.state.covers(text)
	f.state = endingFold(text, data)
	if masked && f.state == noFold {
		f.state = activeFold
	}
	return masked
}

func (f headerFoldState) covers(text string) bool {
	if f == noFold || text == "" {
		return false
	}
	return isBlankByte(text[0]) || f == emptyFold && schemeEnd(asciiLower(text), 0) > 0
}

func endingFold(text string, data []byte) headerFoldState {
	lower := asciiLower(text)
	state := noFold
	for _, word := range headerWords() {
		state = max(state, wordFold(lower, word))
	}
	if state != noFold && validJSONLine(data) {
		return noFold
	}
	return state
}

func wordFold(lower, word string) headerFoldState {
	state := noFold
	for from := 0; from < len(lower); {
		n := strings.Index(lower[from:], word)
		if n < 0 {
			break
		}
		i := from + n
		from = i + 1
		if !wordStart(lower, i) {
			continue
		}
		end, ok := headerPrefixEnd(lower, i)
		if !ok {
			continue
		}
		if end == len(lower) {
			return emptyFold
		}
		state = activeFold
	}
	return state
}

// validJSONLine skips json.Valid for text that cannot be JSON: a failed
// Valid formats an error, which costs hundreds of bytes per line.
func validJSONLine(line []byte) bool {
	trimmed := bytes.TrimLeft(line, " \t\r\n")
	if len(trimmed) == 0 || bytes.IndexByte([]byte("{[\"-0123456789tfn"), trimmed[0]) < 0 {
		return false
	}
	return json.Valid(line)
}
