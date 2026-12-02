package redact

import "testing"

const (
	escapedBareLabel = `prefix\\u0074oken`
	openBareValue    = `"open`
	bearerFixture    = "Bearer fixture"
)

func TestDiagnosticStreamEscapedBareLabelFold(t *testing.T) {
	r := New(Options{})
	for _, tt := range []struct {
		name, label, value, line, next string
	}{
		{"two slashes colon", escapedBareLabel + ": ", openBareValue, "\n", ""},
		{"two slashes equals", escapedBareLabel + "=", openBareValue, "\n", ""},
		{"three slashes", `prefix\\\u0074oken: `, openBareValue, "\n", ""},
		{"four slashes", `prefix\\\\u0074oken=`, openBareValue, "\n", ""},
		{"trailing escape", escapedBareLabel + `\u0078: `, openBareValue, "\n", ""},
		{"single quote and CRLF", escapedBareLabel + "=", "'open", "\r\n", "status: public"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			input := tt.label + tt.value + tt.line + bearerFixture + tt.line + tt.next
			want := tt.label + defaultMask + tt.line + defaultMask + tt.line + tt.next
			checkNestedStream(t, NewDiagnosticStream(r), input, want)
		})
	}
}

func TestDiagnosticStreamBareLabelFoldControls(t *testing.T) {
	r := New(Options{})
	for _, tt := range []struct{ label, value, first, second string }{
		{`prefix\u0074oken: `, openBareValue, defaultMask, bearerFixture},
		{"prefix_token: ", openBareValue, defaultMask, bearerFixture},
		{"prefixtoken: ", openBareValue, defaultMask, bearerFixture},
		{escapedBareLabel + ": ", "open", defaultMask, bearerFixture},
		{escapedBareLabel + ": ", `""`, defaultMask, bearerFixture},
		{`"` + escapedBareLabel + `": `, openBareValue, defaultMask, defaultMask},
		{`prefix\\x74oken: `, openBareValue, openBareValue, bearerFixture},
		{`prefix\\ttoken: `, openBareValue, defaultMask, bearerFixture},
		{`prefix\\/token: `, openBareValue, defaultMask, bearerFixture},
		{`prefix\\u005ftoken: `, openBareValue, defaultMask, bearerFixture},
		{`prefix_token\\u0078: `, openBareValue, defaultMask, bearerFixture},
	} {
		input := tt.label + tt.value + "\n" + bearerFixture + "\n"
		want := tt.label + tt.first + "\n" + tt.second + "\n"
		checkNestedStream(t, NewDiagnosticStream(r), input, want)
	}
}

func TestEscapedBareLabelNonFoldingPaths(t *testing.T) {
	r := New(Options{})
	label := escapedBareLabel + ": "
	tail := "\n" + bearerFixture + "\n"
	input := label + openBareValue + tail
	want := label + defaultMask + tail
	for _, redact := range []func(string) string{r.Redact, r.RedactDiagnostic} {
		if got := redact(input); got != want {
			t.Fatalf("one-shot redaction of %q = %q, want %q", input, got, want)
		}
	}
	checkNestedStream(t, NewStream(r), input, want)
}
