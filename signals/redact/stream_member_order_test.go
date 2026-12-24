package redact

import (
	"strings"
	"testing"
)

func streamCutOutput(redactor *Redactor, input string, cut int) string {
	stream := openStream(redactor)
	return stream.RedactChunk(input[:cut]) + stream.RedactChunk(input[cut:]) + stream.Flush()
}

func requireStreamHidesCanary(t *testing.T, label, input string) {
	t.Helper()
	redactor := New(Options{})
	if strings.Contains(redactor.Redact(input), oracleCanary) {
		t.Fatalf("%s: Redact leaked: %q", label, redactor.Redact(input))
	}
	for cut := range len(input) + 1 {
		if got := streamCutOutput(redactor, input, cut); strings.Contains(got, oracleCanary) {
			t.Fatalf("%s: cut %d leaked: %q", label, cut, got)
		}
	}
	stream := openStream(redactor)
	var bytewise strings.Builder
	for i := range len(input) {
		bytewise.WriteString(stream.RedactChunk(input[i : i+1]))
	}
	if got := bytewise.String() + stream.Flush(); strings.Contains(got, oracleCanary) {
		t.Fatalf("%s: one-byte chunks leaked: %q", label, got)
	}
}

func TestStreamMasksACredentialKeyTooLongForTheMemberMasker(t *testing.T) {
	t.Parallel()
	names := []string{
		strings.Repeat("a", 70) + "password",
		strings.Repeat("a", 70) + `\u0070assword`,
		strings.Repeat(`\u0061`, 70) + "password",
	}
	values := []string{`"` + oracleCanary + `"`, oracleCanary, `{"x":"` + oracleCanary + `"}`}
	for _, name := range names {
		for _, value := range values {
			for _, br := range []string{"\n", "\r\n", "\r"} {
				requireStreamHidesCanary(t, "name "+name[:12], `{"`+name+`":`+value+`}`+br)
				requireStreamHidesCanary(t, "line "+name[:12], `"`+name+`": `+value+br)
			}
		}
	}
}

func TestStreamMasksAJSONObjectEscapedInsideAString(t *testing.T) {
	t.Parallel()
	bodies := []string{
		`{"payload":"{\"password\":\"` + oracleCanary + `\"}"}`,
		`{"msg":"x {\"auth\":\"` + oracleCanary + `\"} y"}`,
		`{"a":["{\"token\":\"` + oracleCanary + `\"}"]}`,
		`'{"payload":"{\"cookie\":\"` + oracleCanary + `\"}"}'`,
	}
	for _, body := range bodies {
		for _, br := range []string{"\n", "\r\n", "\r"} {
			requireStreamHidesCanary(t, body[:20], body+br)
		}
	}
}
