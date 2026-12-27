package jsoncdepth_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/devcontainer/jsoncdepth"
	"github.com/tailscale/hujson"
)

// hujsonDepth returns the nesting depth of the tree the real parser builds.
func hujsonDepth(v hujson.Value) int {
	switch x := v.Value.(type) {
	case *hujson.Object:
		deepest := 0
		for _, m := range x.Members {
			deepest = max(deepest, hujsonDepth(m.Value))
		}
		return deepest + 1
	case *hujson.Array:
		deepest := 0
		for _, e := range x.Elements {
			deepest = max(deepest, hujsonDepth(e))
		}
		return deepest + 1
	}
	return 0
}

func assertMatchesHujson(t *testing.T, data []byte) {
	t.Helper()
	v, err := hujson.Parse(data)
	if err != nil {
		return
	}
	depth := hujsonDepth(v)
	if err := jsoncdepth.Check(data, max(depth, 1)); err != nil {
		t.Fatalf("Check(%q, %d) = %v, but the parser reaches depth %d", data, depth, err, depth)
	}
	if depth < 2 {
		return
	}
	if err := jsoncdepth.Check(data, depth-1); !errors.Is(err, jsoncdepth.ErrTooDeep) {
		t.Fatalf(
			"Check(%q, %d) = %v, but the parser reaches depth %d",
			data, depth-1, err, depth,
		)
	}
}

func TestCheckMatchesHujson(t *testing.T) {
	for _, data := range []string{
		`{}`,
		`[[],[],{}]`,
		`{"a":[{"b":[1,2,{"c":{}}]}],}`,
		`[1,2,3,]`,
		"[/* [[ */ [] // {{\n]",
		"/* [[ */ {\"a\": // [\n [ ]}",
		`["[[{{", "\\", "\"[", {"k]":"}"}]`,
		`{"a/*":[1], "b//":[[2]]}`,
		"[1/*]*/,[ ]]",
		"[/**//**/[[ ]]]",
		"[/*/ [[ */ ]",
		"// [[\n[[]]",
		strings.Repeat("[", 40) + strings.Repeat("]", 40),
		strings.Repeat(`{"a":`, 40) + "1" + strings.Repeat("}", 40),
	} {
		assertMatchesHujson(t, []byte(data))
	}
}

func FuzzCheckMatchesHujson(f *testing.F) {
	for _, seed := range []string{
		`[{"a":[]}]`,
		"[/* [[ */ \"\\\"\" // {{\n]",
		`[[],{},[[]]]`,
		"{\"a\": /* ] */ [1,],}",
		"[/**/[ ]/*/ ]*/]",
	} {
		f.Add([]byte(seed))
	}
	f.Fuzz(func(t *testing.T, data []byte) {
		assertMatchesHujson(t, data)
	})
}
