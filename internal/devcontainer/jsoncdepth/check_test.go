package jsoncdepth_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/devcontainer/jsoncdepth"
)

func TestCheckLargeInputs(t *testing.T) {
	const size = 1 << 20
	const object = `{"a":`
	for _, data := range []string{
		strings.Repeat("[", size),
		strings.Repeat(object, size/len(object)+1),
	} {
		if err := jsoncdepth.Check([]byte(data), 0); !errors.Is(err, jsoncdepth.ErrTooDeep) {
			t.Fatalf("Check(%d bytes) = %v, want ErrTooDeep", len(data), err)
		}
	}
}

func TestCheckLimits(t *testing.T) {
	const limit = 3
	tests := []struct {
		name string
		at   string
		over string
	}{
		{"arrays", `[[[]]]`, `[[[[]]]]`},
		{"objects", `{"a":{"b":{}}}`, `{"a":{"b":{"c":{}}}}`},
		{"mixed", `[{"a":[]}]`, `[{"a":[{}]}]`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := jsoncdepth.Check([]byte(tt.at), limit); err != nil {
				t.Fatalf("at limit: %v", err)
			}
			if err := jsoncdepth.Check(
				[]byte(tt.over),
				limit,
			); !errors.Is(
				err,
				jsoncdepth.ErrTooDeep,
			) {
				t.Fatalf("above limit: got %v, want ErrTooDeep", err)
			}
		})
	}
}

func TestCheckDefaultLimit(t *testing.T) {
	const wantLimit = 64
	for _, limit := range []int{0, -1} {
		at := strings.Repeat("[", wantLimit)
		if err := jsoncdepth.Check([]byte(at), limit); err != nil {
			t.Fatalf("at default limit with maxDepth=%d: %v", limit, err)
		}
		var depthErr *jsoncdepth.DepthError
		err := jsoncdepth.Check([]byte(at+"["), limit)
		if !errors.As(err, &depthErr) || depthErr.Limit != wantLimit {
			t.Fatalf(
				"above default limit with maxDepth=%d: got %v, want limit %d",
				limit,
				err,
				wantLimit,
			)
		}
	}
}

func TestCheckIgnoresBrackets(t *testing.T) {
	tests := []struct {
		name string
		data string
	}{
		{"empty", ""},
		{"whitespace", " \t\r\n"},
		{"quoted brackets", `["[[{{}}]]"]`},
		{"escaped quote", `["a\"[[{{"]`},
		{"escaped backslash", `["\\", "\\"]`},
		{"trailing escape", `["[[{{\`},
		{"unterminated string", `["[[{{`},
		{"line comment", "[// [[{{\r\n]"},
		{"line comment at EOF", "[]// [[{{"},
		{"block comment", "[/* [[{{ */]"},
		{"unterminated block comment", "[/* [[{{"},
		{"unbalanced closers", "]}}[]"},
		{"single slash", "/"},
		{"empty block comment", "[/**/]"},
		{"block comment opener only", "[/*/ [[{{"},
		{"line comment ends at LF only", "[// [[\r{{\n]"},
		{"separator in line comment", "[// [[\u2028{{\n]"},
		{"comment after value", "[1/*x*/]"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := jsoncdepth.Check([]byte(tt.data), 1); err != nil {
				t.Fatalf("Check(%q, 1) = %v, want nil", tt.data, err)
			}
		})
	}
}

func TestCheckResumesCounting(t *testing.T) {
	for _, data := range []string{
		`["\\", []]`,
		"[// ]]}\n[]]",
		"[/* ]]} */[]]",
		"]}}[[]]",
		"/[[]]",
	} {
		if err := jsoncdepth.Check([]byte(data), 1); !errors.Is(err, jsoncdepth.ErrTooDeep) {
			t.Errorf("Check(%q, 1) = %v, want ErrTooDeep", data, err)
		}
	}
}

func TestCheckSiblingContainers(t *testing.T) {
	for _, data := range []string{
		`[[],[],[],[]]`,
		`[{},{},{},{}]`,
		`[{}[]{}[]]`,
		`[[],{},[],{}]`,
	} {
		if err := jsoncdepth.Check([]byte(data), 2); err != nil {
			t.Errorf("Check(%q, 2) = %v, want nil", data, err)
		}
	}
	const siblings = 200
	data := "[" + strings.Repeat("{},[],", siblings) + "[]]"
	if err := jsoncdepth.Check([]byte(data), 0); err != nil {
		t.Errorf("Check(%d sibling containers) = %v, want nil", siblings*2+2, err)
	}
}

func TestCheckAfterBlockComments(t *testing.T) {
	const prefix = "/**//**/ "
	if err := jsoncdepth.Check([]byte(prefix+"[[ ]]"), 2); err != nil {
		t.Errorf("at limit: %v", err)
	}
	if err := jsoncdepth.Check(
		[]byte(prefix+"[[[ ]]]"),
		2,
	); !errors.Is(
		err,
		jsoncdepth.ErrTooDeep,
	) {
		t.Errorf("above limit: got %v, want ErrTooDeep", err)
	}
}

func TestCheckDepthError(t *testing.T) {
	const canary = "SECRETCANARY"
	err := jsoncdepth.Check([]byte(`{"outer":{"`+canary+`":{}}}`), 2)
	var depthErr *jsoncdepth.DepthError
	if !errors.Is(err, jsoncdepth.ErrTooDeep) || !errors.As(err, &depthErr) {
		t.Fatalf("got %v, want DepthError wrapping ErrTooDeep", err)
	}
	if depthErr.Limit != 2 {
		t.Errorf("Limit = %d, want 2", depthErr.Limit)
	}
	got := err.Error()
	if strings.Contains(got, canary) {
		t.Error("error includes input content")
	}
	if want := "json nesting exceeds the limit of 2 levels"; got != want {
		t.Errorf("Error() = %q, want %q", got, want)
	}
}

const (
	stNormal = iota
	stString
	stStringEscape
	stSlash
	stLine
	stBlock
	stBlockStar
)

type refScanner struct {
	state, depth, deepest int
}

// refMaxDepth is a byte-at-a-time reference for the deepest nesting outside strings and comments.
func refMaxDepth(data []byte) int {
	var s refScanner
	for _, c := range data {
		s.step(c)
	}
	return s.deepest
}

func (s *refScanner) step(c byte) {
	switch s.state {
	case stString:
		s.inString(c)
	case stStringEscape:
		s.state = stString
	case stLine:
		if c == '\n' {
			s.state = stNormal
		}
	case stBlock, stBlockStar:
		s.inBlock(c)
	case stSlash:
		s.afterSlash(c)
	default:
		s.normal(c)
	}
}

func (s *refScanner) inString(c byte) {
	switch c {
	case '\\':
		s.state = stStringEscape
	case '"':
		s.state = stNormal
	}
}

func (s *refScanner) inBlock(c byte) {
	switch {
	case c == '/' && s.state == stBlockStar:
		s.state = stNormal
	case c == '*':
		s.state = stBlockStar
	default:
		s.state = stBlock
	}
}

func (s *refScanner) afterSlash(c byte) {
	switch c {
	case '/':
		s.state = stLine
	case '*':
		s.state = stBlock
	default:
		s.state = stNormal
		s.normal(c)
	}
}

func (s *refScanner) normal(c byte) {
	switch c {
	case '[', '{':
		s.depth++
		s.deepest = max(s.deepest, s.depth)
	case ']', '}':
		s.depth = max(0, s.depth-1)
	case '"':
		s.state = stString
	case '/':
		s.state = stSlash
	}
}

func TestRefMaxDepth(t *testing.T) {
	for data, want := range map[string]int{
		`[[],[]]`:        2,
		`[{},{}]`:        2,
		"/**//**/ [[ ]]": 2,
		"/*/ [[ */ [ ]":  1,
		"[// [[\n]":      1,
		`["\\", []]`:     2,
		"]}[[":           2,
		"/[[]]":          2,
	} {
		if got := refMaxDepth([]byte(data)); got != want {
			t.Errorf("refMaxDepth(%q) = %d, want %d", data, got, want)
		}
	}
}

func FuzzCheck(f *testing.F) {
	f.Add([]byte(`[{"a":[]}]`), uint8(2))
	f.Add([]byte("[/* [[ */ \"\\\"\" // {{\n]"), uint8(0))
	f.Add([]byte(`["[[{{\`), uint8(0))
	f.Fuzz(func(t *testing.T, data []byte, limit uint8) {
		n := int(limit) + 1
		deepest := refMaxDepth(data)
		err := jsoncdepth.Check(data, n)
		if want := deepest > n; (err != nil) != want {
			t.Fatalf("Check(limit %d) = %v, reference deepest nesting is %d", n, err, deepest)
		}
	})
}
