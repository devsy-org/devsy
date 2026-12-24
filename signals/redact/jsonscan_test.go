package redact

import (
	"encoding/json"
	"strings"
	"testing"
)

// scanWhole reports whether the scanner sees text as one document followed
// only by white space, as json.Valid does.
func scanWhole(text string) bool {
	var scanner jsonScanner
	for i := range len(text) {
		switch scanner.feed(text[i]) {
		case statusDone:
			return strings.Trim(text[i+1:], " \t\r\n") == ""
		case statusInvalid, statusIdle:
			return false
		case statusOpen:
		}
	}
	return false
}

func TestJSONScannerMatchesEncodingJSON(t *testing.T) {
	t.Parallel()
	for _, text := range []string{
		"{}", "[]", "[1,2,3]", "[ 1 , -2.5e+10 , 0 ]", `{"a":{"b":[true,false,null]}}`,
		`{"a":"\u00e9\n\"x\"\\"}`, "{\n  \"a\": 1\n}", "[01]", "[1.]", "[.5]", "[1e]", "[-]",
		"[1,]", "{\"a\":1,}", "{a:1}", "{\"a\" 1}", "[tru]", "[true false]", "[nul]",
		"{\"a\":\"x\ny\"}", `{"a":"\x"}`, `{"a":"\u12G4"}`, "[1 2]", "{}}", "[[]", "[1]x",
	} {
		want := json.Valid([]byte(text)) && (text[0] == '{' || text[0] == '[')
		if got := scanWhole(text); got != want {
			t.Errorf("scanWhole(%q) = %v, want %v", text, got, want)
		}
	}
}

func FuzzJSONScannerMatchesEncodingJSON(f *testing.F) {
	for _, seed := range []string{"{}", "[1,2]", `{"a":[1,{"b":null}]}`, "[1e5,-0.5]", `["\u00e9"]`} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, text string) {
		if text == "" || (text[0] != '{' && text[0] != '[') {
			return
		}
		if got, want := scanWhole(text), json.Valid([]byte(text)); got != want {
			t.Fatalf("scanWhole(%q) = %v, json.Valid = %v", text, got, want)
		}
	})
}

func TestJSONScannerDepthLimit(t *testing.T) {
	t.Parallel()
	var scanner jsonScanner
	status := statusIdle
	for range maxScanDepth + 1 {
		status = scanner.feed('[')
	}
	if status != statusInvalid || !scanner.tooDeep {
		t.Fatalf("status = %v, tooDeep = %v", status, scanner.tooDeep)
	}
}

func TestRedactDocuments(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, test := range []struct{ input, want string }{
		{`{"a":1}{"Cookie":"x"}`, `{"a":1}{"Cookie":"***"}`},
		{`{"a":1} then {"token":"x"} end`, `{"a":1} then {"token":"***"} end`},
		{`[1, 2 workers] {"token":"x"}`, `[1, 2 workers] {"token":"***"}`},
		{"[INFO] ready", "[INFO] ready"},
		{"[10] Starting", "[10] Starting"},
		{`{"a":1} Authorization: Bearer x`, `{"a":1} Authorization: ***`},
		{`[{"token":"x"}, broken`, `[{"token":"***"}, broken`},
		{strings.Repeat("[", maxScanDepth+5), defaultMask},
	} {
		if got := r.Redact(test.input); got != test.want {
			t.Errorf("Redact(%q) = %q, want %q", test.input, got, test.want)
		}
	}
}

func TestRedactDocumentsRegisteredValueAcrossDocuments(t *testing.T) {
	t.Parallel()
	r := New(Options{Values: []string{"}{"}})
	if got := r.Redact(`{"a":1}{"b":2}`); got != defaultMask {
		t.Fatalf("got %q", got)
	}
}
