// Package jsoncdepth limits JSONC nesting because the parser recurses once per nesting level.
package jsoncdepth

import (
	"errors"
	"fmt"
)

// DefaultMaxDepth is the limit used when Check receives a nonpositive limit.
const DefaultMaxDepth = 64

// ErrTooDeep indicates that the nesting limit was exceeded.
var ErrTooDeep = errors.New("json nesting too deep")

// DepthError reports the nesting limit that was exceeded.
type DepthError struct {
	Limit int
}

// Error describes the nesting limit without including any input.
func (e *DepthError) Error() string {
	return fmt.Sprintf("json nesting exceeds the limit of %d levels", e.Limit)
}

// Unwrap returns ErrTooDeep.
func (e *DepthError) Unwrap() error {
	return ErrTooDeep
}

// Check returns a DepthError if JSONC nesting exceeds maxDepth. It does not validate syntax.
func Check(data []byte, maxDepth int) error {
	if maxDepth <= 0 {
		maxDepth = DefaultMaxDepth
	}
	depth := 0
	for len(data) > 0 {
		switch data[0] {
		case '[', '{':
			depth++
			if depth > maxDepth {
				return &DepthError{Limit: maxDepth}
			}
		case ']', '}':
			depth = max(0, depth-1)
		case '"':
			data = data[1+stringLen(data[1:]):]
			continue
		case '/':
			data = data[1+commentLen(data[1:]):]
			continue
		}
		data = data[1:]
	}
	return nil
}

func stringLen(data []byte) int {
	for i := 0; i < len(data); i++ {
		switch data[i] {
		case '\\':
			i++
		case '"':
			return i + 1
		}
	}
	return len(data)
}

func commentLen(data []byte) int {
	if len(data) == 0 {
		return 0
	}
	switch data[0] {
	case '/':
		for i, b := range data {
			if b == '\n' {
				return i + 1
			}
		}
	case '*':
		return blockCommentLen(data)
	default:
		return 0
	}
	return len(data)
}

func blockCommentLen(data []byte) int {
	for i := 1; i+1 < len(data); i++ {
		if data[i] == '*' && data[i+1] == '/' {
			return i + 2
		}
	}
	return len(data)
}
