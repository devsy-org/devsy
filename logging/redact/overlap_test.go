package redact

import (
	"os"
	"strings"
	"testing"
)

func TestEscapedMemberFolds(t *testing.T) {
	r := New(Options{})
	prefixes := []string{"note "}
	if os.Getenv("REDACT_EXTENDED") != "" {
		prefixes = append(prefixes, "", "note {")
	}
	for depth := 2; depth <= 6; depth++ {
		for _, prefix := range prefixes {
			for _, name := range credentialFields {
				label := prefix + escapeLevels(`"`+name+`": `, depth)
				checkEscapedMemberFolds(t, r, label, depth)
			}
		}
	}
}

func checkEscapedMemberFolds(t *testing.T, r *Redactor, label string, depth int) {
	t.Helper()
	const continuation = "\r\nBearer fixtureContinuation\r\npublic"
	for _, value := range []string{`""`, `"unfinished`, `"unfinished\"embedded`, `"closed\\"`} {
		input := label + escapeLevels(value, depth) + continuation
		plain := label + "***" + continuation
		diagnostic, stream := label+"***\r\npublic", label+"***\r\n***\r\npublic"
		if strings.HasPrefix(value, `"closed`) {
			diagnostic, stream = plain, plain
		}
		checkNestedSpans(t, r, input, [3]string{plain, diagnostic, stream})
	}
}

func TestDiagnosticFoldMatrix(t *testing.T) {
	r := New(Options{})
	foldMatrixInputs(func(first, continuation string) {
		const public = "\r\npublic"
		input := first + continuation + public
		plain := r.Redact(first) + continuation + public
		checkMatrixOutput(t, "Redact", r.Redact(input), plain)
		checkMatrixOutput(t, "NewStream", redactWholeStream(NewStream(r), input), plain)
		checkMatrixOutput(t, "RedactDiagnostic", r.RedactDiagnostic(input), "")
		checkMatrixOutput(
			t,
			"NewDiagnosticStream",
			redactWholeStream(NewDiagnosticStream(r), input),
			"",
		)
	})
}

func foldMatrixInputs(check func(first, continuation string)) {
	for depth := range 6 {
		for _, prefix := range []string{"", "note ", "note {"} {
			foldMatrixLine(depth, prefix, check)
		}
	}
}

func foldMatrixLine(depth int, prefix string, check func(first, continuation string)) {
	for _, value := range []string{"", `""`, `"`, `"fixtureOpen`, `"fixtureOpen\"embedded`} {
		first := prefix + escapeLevels(`"Authorization": `+value, depth)
		for _, next := range []string{"Bearer ", "Basic ", "\t"} {
			check(first, "\r\n"+next+"fixtureContinuation")
		}
	}
}

func checkMatrixOutput(t *testing.T, api, out, plain string) {
	t.Helper()
	if plain != "" {
		if out != plain {
			t.Fatalf("%s changed plain rendering: %q, want %q", api, out, plain)
		}
		return
	}
	if strings.Contains(out, "fixtureContinuation") || !strings.HasSuffix(out, "\r\npublic") {
		t.Fatalf("%s did not isolate the continuation: %q", api, out)
	}
}

func redactWholeStream(stream *Stream, input string) string {
	return stream.RedactChunk(input) + stream.Flush()
}

func TestEscapedSiblingFeedback(t *testing.T) {
	r := New(Options{})
	for depth := 2; depth <= 6; depth++ {
		label := "note " + escapeLevels(`"Authorization": `, depth)
		tail := ", " + escapeLevels(`"public":"readable\"still"`, depth)
		input, want := label+`"fixture"`+tail, label+`"***"`+tail
		checkNestedSpans(t, r, input, [3]string{want, want, want})
		checkNestedSpans(t, r, want, [3]string{want, want, want})
	}
}

func TestEscapedCredentialNameDecoding(t *testing.T) {
	r := New(Options{})
	names := []string{
		`pass\u002eword`, `api\u005fkey`, `api\u002dkey`, `tok\u0065n`,
		`\uD801\uDC00_token`, `tok\uDC00en`, `tok\uD801en`, `tok\uDC00\uD801en`, "tok\xffen",
	}
	for _, name := range names {
		for _, prefix := range []string{"", logPrefix} {
			checkEscapedName(t, r, prefix, name)
		}
	}
}

func TestDecodedSurrogatePairDoesNotJoinAuthComponent(t *testing.T) {
	r := New(Options{})
	for _, name := range []string{`au\uD801\uDC00th`, "au\U00010400th"} {
		for _, prefix := range []string{"", logPrefix} {
			for depth := range 4 {
				input := prefix + escapeLevels(`{"`+name+`":"readable"}`, depth)
				checkNestedSpans(t, r, input, [3]string{input, input, input})
			}
		}
	}
}

func TestEscapedBareCredentialKeepsPreviousSuffix(t *testing.T) {
	r := New(Options{})
	for depth := 1; depth <= 6; depth++ {
		label := "note " + escapeLevels(`foo\u0041uth: `, depth)
		want := label + "***"
		checkNestedSpans(t, r, label+nameFixture, [3]string{want, want, want})
	}
}

func checkEscapedName(t *testing.T, r *Redactor, prefix, name string) {
	t.Helper()
	const sibling = "visibleSibling"
	member := `"` + name + `":"` + nameFixture + `"`
	for depth := range 4 {
		checkRedactionCanaries(t, r, prefix+escapeLevels(member, depth), "")
		input := prefix + escapeLevels("{"+member+`,"`+sibling+`":1}`, depth)
		readable := ""
		if depth == 0 {
			readable = sibling
		}
		checkRedactionCanaries(t, r, input, readable)
	}
}

const nameFixture = "fixtureNameValue"

func checkRedactionCanaries(t *testing.T, r *Redactor, input, readable string) {
	t.Helper()
	want := [3]string{
		r.Redact(input), r.RedactDiagnostic(input),
	}
	stream := NewDiagnosticStream(r)
	want[2] = stream.RedactChunk(input) + stream.Flush()
	for _, output := range want {
		if strings.Contains(output, nameFixture) || !strings.Contains(output, readable) {
			t.Fatalf("canary mismatch for %q: %q", input, output)
		}
	}
	checkNestedSpans(t, r, input, want)
}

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
	} {
		checkNestedSpans(t, r, test.input, test.want)
	}
	const input = "\\u0041uthorization: \"open\r\nBasic fixtureTail"
	t.Run("plain paths", func(t *testing.T) {
		const want = "\\u0041uthorization: [MASK]\r\nBasic fixtureTail"
		if r.Redact(input) != want {
			t.Fatal("plain redaction changed the record boundary")
		}
		checkNestedStream(t, NewStream(r), input, want)
	})
	t.Run("diagnostic stream", func(t *testing.T) {
		checkNestedStream(
			t, NewDiagnosticStream(r), input,
			"\\u0041uthorization: [MASK]\r\n[MASK]",
		)
	})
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
