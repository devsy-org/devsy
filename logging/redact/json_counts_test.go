package redact

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestLogJSONTokenCounts(t *testing.T) {
	r := New(Options{})
	for _, test := range []struct {
		name, input, want string
	}{
		{
			name: "counts",
			input: `{"max_tokens":2048,"prompt_tokens":42,"completion_tokens":0,` +
				`"total_tokens":42,"token_count":42,"tokens_used":42}`,
		},
		{
			name:  "nested counts and precision",
			input: `{"usage":[{"token_count":-1},{"tokens_used":9223372036854775808}]}`,
		},
		{
			name:  "embedded usage string",
			input: `{"message":"{\"total_tokens\":42}","total_tokens":14}`,
			want:  `{"message":"{\"total_tokens\":\"***\"}","total_tokens":14}`,
		},
		{
			name: "other types",
			input: `{"completion_tokens":1.5,"max_tokens":2e3,"prompt_tokens":"42",` +
				`"token_count":null,"tokens_used":[42],"total_tokens":true}`,
			want: `{"completion_tokens":"***","max_tokens":"***","prompt_tokens":"***",` +
				`"token_count":"***","tokens_used":"***","total_tokens":"***"}`,
		},
		{
			name:  "other names",
			input: `{"X-Api-Key-name":42,"cached_tokens":42,"cookiejar":42,"secretary":42,"tokens":42}`,
			want:  `{"X-Api-Key-name":"***","cached_tokens":"***","cookiejar":"***","secretary":"***","tokens":"***"}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			want := test.want
			if want == "" {
				want = test.input
			}
			assertTokenCountOutput(t, r, test.input, want)
		})
	}
}

func TestLogJSONTokenCountsRespectRegisteredValues(t *testing.T) {
	r := New(Options{Values: []string{"5731"}})
	assertTokenCountOutput(t, r, `{"total_tokens":5731}`, `{"total_tokens":"***"}`)
}

func TestTokenCountsLeaveOtherRedactionPathsUnchanged(t *testing.T) {
	r := New(Options{})
	assertTokenCountOutput(t, r, "total_tokens=42", "total_tokens=***")
	const line = `{"total_tokens":42}`
	assertCredentialStreamCuts(t, NewStream(r), line+"\r\nnext\n", line+"\r\nnext\n")
	assertCredentialStreamCuts(t, NewDiagnosticStream(r), line+"\r\nnext\n", line+"\r\nnext\n")

	const data = `{"total_tokens":42,"prompt_tokens":"42"}`
	value, ok := r.SanitizeJSON([]byte(data)).(map[string]any)
	if !ok || value["total_tokens"] != json.Number("42") || value["prompt_tokens"] != "42" {
		t.Errorf("SanitizeJSON(%q) = %#v", data, value)
	}
	if got := r.RedactField("prompt_tokens", "42"); got != "42" {
		t.Errorf("RedactField(prompt_tokens, 42) = %q", got)
	}
}

func TestStructuredJSONStringsKeepCountMasking(t *testing.T) {
	r := New(Options{})
	const (
		count       = `{"total_tokens":42}`
		maskedCount = `{"total_tokens":"***"}`
		usage       = `{"note":"{\"total_tokens\":42}"}`
		maskedUsage = `{"note":"{\"total_tokens\":\"***\"}"}`
	)
	if got := r.RedactField("usage", usage); got != maskedUsage {
		t.Errorf("RedactField(usage, %q) = %q, want %q", usage, got, maskedUsage)
	}
	input, err := json.Marshal([]any{map[string]any{count: map[string]any{"usage": usage}}})
	if err != nil {
		t.Fatal(err)
	}
	want := []any{map[string]any{maskedCount: map[string]any{"usage": maskedUsage}}}
	if got := r.SanitizeJSON(input); !reflect.DeepEqual(got, want) {
		t.Errorf("SanitizeJSON(%s) = %#v, want %#v", input, got, want)
	}
}

func assertTokenCountOutput(t *testing.T, r *Redactor, input, want string) {
	t.Helper()
	if got := r.Redact(input); got != want {
		t.Errorf("Redact(%q) = %q, want %q", input, got, want)
	}
	if got := r.RedactDiagnostic(input); got != want {
		t.Errorf("RedactDiagnostic(%q) = %q, want %q", input, got, want)
	}
	assertCredentialStreamCuts(t, NewStream(r), input, want)
	assertCredentialStreamCuts(t, NewDiagnosticStream(r), input, want)
}
