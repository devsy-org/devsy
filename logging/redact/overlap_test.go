package redact

import (
	"os"
	"strings"
	"testing"
)

func TestNestedCredentialSpans(t *testing.T) {
	r := New(Options{})
	names := []string{"token", "x_Cookie", "cookie_token", "Authorization_token"}
	nested := []string{"Cookie", "AUTHORIZATION", "X-Api-\u212aey"}
	prefixes := []string{"msg "}
	if os.Getenv("REDACT_EXTENDED") != "" {
		names = append(
			names,
			"password",
			"passwd",
			"fooAuthorization",
			"http.auth",
			"credential",
			"API_KEY",
		)
		nested = append(nested, credentialFields...)
		prefixes = append(prefixes, "", "msg with spaces ", "key: failure ")
	}
	for _, prefix := range prefixes {
		for _, name := range names {
			for _, header := range nested {
				checkNestedHeader(t, r, prefix, [2]string{name, header})
			}
		}
	}
}

func checkNestedHeader(t *testing.T, r *Redactor, prefix string, fields [2]string) {
	t.Helper()
	const fixture = "fixtureNested"
	const tail = "fixtureTail"
	for _, quote := range []string{`"`, "'"} {
		label := prefix + quote + fields[0] + quote + ":"
		head := label + quote + fields[1] + ": " + fixture + quote
		masked := label + "***"
		sibling := head + `, "public":"` + tail + `"`
		checkNestedSpans(t, r, sibling, [3]string{masked, masked, masked})
		for _, lineBreak := range []string{"\n", "\r\n", "\r"} {
			input := head + lineBreak + "  " + tail + lineBreak + "public"
			plain := masked + lineBreak + "  " + tail + lineBreak + "public"
			diagnostic := masked + lineBreak + "public"
			stream := masked + lineBreak + "***" + lineBreak + "public"
			checkNestedSpans(t, r, input, [3]string{plain, diagnostic, stream})
		}
	}
}

func TestNestedMembersExtendCredentialSpans(t *testing.T) {
	r := New(Options{Mask: "[MASK]"})
	const maskedOuter = `msg "token":[MASK]`
	const maskedCookie = "msg {\"Cookie\":[MASK]}\n  public"
	const maskedEscaped = "\\u0041uthorization: [MASK]\r\nBasic fixtureTail"
	for _, test := range []struct {
		input string
		want  [3]string
	}{
		{
			`msg "token":"'Cookie': 'fixtureNested'", "public":"fixtureTail"`,
			[3]string{maskedOuter, maskedOuter, maskedOuter},
		},
		{
			"msg Cookie: \"password\": \"open\r\nBearer fixtureTail\r\npublic",
			[3]string{
				"msg Cookie: [MASK]\r\nBearer fixtureTail\r\npublic",
				"msg Cookie: [MASK]\r\npublic",
				"msg Cookie: [MASK]\r\n[MASK]\r\npublic",
			},
		},
		{
			"msg {\"Cookie\":\"Cookie: fixtureNested\"}\n  public",
			[3]string{maskedCookie, maskedCookie, maskedCookie},
		},
		{
			"msg \"token\":\"\"X-Amz-\u017fecurity-To\u212aen\":\"open\nBearer fixtureTail",
			[3]string{
				maskedOuter + "\nBearer fixtureTail",
				maskedOuter,
				maskedOuter + "\n[MASK]",
			},
		},
		{
			"\\u0041uthorization: \"open\r\nBasic fixtureTail",
			[3]string{
				maskedEscaped,
				maskedEscaped,
				"\\u0041uthorization: [MASK]\r\n[MASK]",
			},
		},
	} {
		checkNestedSpans(t, r, test.input, test.want)
	}
}

func checkNestedSpans(t *testing.T, r *Redactor, input string, want [3]string) {
	t.Helper()
	if got := r.Redact(input); got != want[0] {
		t.Errorf("Redact(%q) = %q, want %q", input, got, want[0])
	}
	if got := r.RedactDiagnostic(input); got != want[1] {
		t.Errorf("RedactDiagnostic(%q) = %q, want %q", input, got, want[1])
	}
	checkNestedStream(t, NewStream(r), input, want[0])
	checkNestedStream(t, NewDiagnosticStream(r), input, want[2])
}

func checkNestedStream(t *testing.T, stream *Stream, input, want string) {
	t.Helper()
	for split := 0; split <= len(input); split++ {
		got := stream.RedactChunk(
			input[:split],
		) + stream.RedactChunk(
			input[split:],
		) + stream.Flush()
		if got != want {
			t.Fatalf("stream for %q at split %d = %q, want %q", input, split, got, want)
		}
	}
	var output strings.Builder
	for i := range len(input) {
		output.WriteString(stream.RedactChunk(input[i : i+1]))
	}
	output.WriteString(stream.Flush())
	if got := output.String(); got != want {
		t.Fatalf("stream for %q bytewise = %q, want %q", input, got, want)
	}
}
