package redact

import (
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	canary       = "canary-value-7c1f"
	cookieField  = "Cookie"
	maskedCookie = `{"Cookie":***`
)

var pinnedCredentialFields = []string{
	"Authorization", "Proxy-Authorization", cookieField, "Set-Cookie", "Cookie2", "Set-Cookie2",
	"X-Api-Key", "X-Auth-Token", "X-Amz-Security-Token",
}

var pinnedStructuredMarkers = []string{
	"PASSWORD", "PASSWD", "TOKEN", "SECRET", "API_KEY", "APIKEY",
	"CREDENTIAL", "PRIVATE_KEY", "ACCESS_KEY", "JWT", "PASSPHRASE",
}

func nameVariants(name string) []string {
	return []string{name, strings.ToUpper(name), strings.ToLower(name)}
}

func credentialFieldForms(name string) map[string]string {
	forms := map[string]string{
		"header":        name + ": " + canary,
		"header equals": name + "=" + canary,
		"spaced header": name + " :\t" + canary,
		"json member":   `{"` + name + `":"` + canary + `","public":1}`,
		"map dump":      "{'" + name + "': '" + canary + "'",
		"mid line":      "prefix {\"" + name + "\":\"" + canary + "\"} suffix",
		"truncated":     "prefix {\"a\":{\"" + name + "\":\"" + canary,
	}
	for depth := range 4 {
		quote := strings.Repeat(`\`, 1<<depth-1) + `"`
		forms[quote] = "log {" + quote + name + quote + ": " + quote + canary + quote + "} end"
	}
	return forms
}

func TestCredentialFieldListMatchesThePinnedNames(t *testing.T) {
	if len(credentialFields) != len(pinnedCredentialFields) {
		t.Fatalf("credentialFields = %v, want %v", credentialFields, pinnedCredentialFields)
	}
	for i, name := range pinnedCredentialFields {
		if credentialFields[i] != name {
			t.Errorf("credentialFields[%d] = %q, want %q", i, credentialFields[i], name)
		}
	}
	markers := slices.DeleteFunc(slices.Clone(sensitiveKeyMarkers), func(name string) bool {
		return name == "AUTH"
	})
	if !slices.Equal(markers, pinnedStructuredMarkers) ||
		!slices.Contains(sensitiveKeyMarkers, "AUTH") {
		t.Errorf(
			"sensitiveKeyMarkers = %v, want AUTH and %v",
			sensitiveKeyMarkers,
			pinnedStructuredMarkers,
		)
	}
}

func TestEveryCredentialFieldIsMaskedInEveryForm(t *testing.T) {
	r := New(Options{})
	for _, name := range credentialNameCases() {
		t.Run(name, func(t *testing.T) {
			for _, variant := range nameVariants(name) {
				for form, input := range credentialFieldForms(variant) {
					assertCredentialCuts(t, r, form, input)
				}
			}
		})
	}
}

func TestNewCredentialNamesKeepExistingValueFraming(t *testing.T) {
	r := New(Options{})
	for input, want := range map[string]string{
		"HTTP_AUTHORIZATION=  " + canary + " tail":       "HTTP_AUTHORIZATION=  ***",
		`{"fooAuthorization":"` + canary + `","x":"ok"}`: `{"fooAuthorization":"***","x":"ok"}`,
		`map {'x.api.key':'` + canary + `', 'x':'ok'}`:   `map {'x.api.key':***, 'x':'ok'}`,
		`note \"accesskey\":\"` + canary + `\" and tail`: `note \"accesskey\":***`,
	} {
		assertCredentialCuts(t, r, "framing", input)
		if got := r.Redact(input); got != want {
			t.Errorf("Redact(%q) = %q, want %q", input, got, want)
		}
	}
}

func credentialNameCases() []string {
	forms := []string{
		"HTTP_AUTHORIZATION", "X_Api_Key", "x.api.key", "fooAuthorization", "AuthorizationValue",
		"x_auth_token", "HTTP_AUTH", "http.auth", "http-auth", "auth",
		"pass.word", "privatekey", "access-key", "Set_Cookie2", "Coo\u212aie",
		"max_tokens", "tokens_used", "token_count", "secretary",
		"X-Api-Keys", "x-api-key-name", "x-api-keyring", "Previous-Cookie",
		"pr\u00e9fixe_token", "\u4e2d\u0662Authorization",
		"pr\u00e9fixe-Coo\u212aie", "\u017fecret", "pr\xfffixe_to\xffken",
	}
	return slices.Concat(pinnedCredentialFields, pinnedStructuredMarkers, forms)
}

func TestUnicodeEscapesInCredentialNames(t *testing.T) {
	r := New(Options{})
	for form, input := range credentialFieldForms(`pr\u00e9fixe_token`) {
		assertCredentialCuts(t, r, form, input)
	}
}

func TestExpandedNamesPreserveOverlappingLegacySpans(t *testing.T) {
	r := New(Options{})
	overlap := `msg "token":"Cookie: ` + canary + `"`
	const masked = `msg "token":***`
	for _, test := range []struct {
		name, input, plain, diagnostic, diagnosticStream string
	}{
		{"same line", overlap + `, "public":"TAIL"`, masked, masked, masked},
		{"indented continuation", overlap + "\n  TAIL", masked + "\n  TAIL", masked, masked + "\n***"},
		{
			"public line after continuation",
			overlap + "\n  TAIL\npublic",
			masked + "\n  TAIL\npublic",
			masked + "\npublic",
			masked + "\n***\npublic",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			if got := r.Redact(test.input); got != test.plain {
				t.Errorf("plain: got %q, want %q", got, test.plain)
			}
			if got := r.RedactDiagnostic(test.input); got != test.diagnostic {
				t.Errorf("diagnostic: got %q, want %q", got, test.diagnostic)
			}
			assertCredentialStreamCuts(t, NewStream(r), test.input, test.plain)
			assertCredentialStreamCuts(t, NewDiagnosticStream(r), test.input, test.diagnosticStream)
		})
	}
}

func assertCredentialCuts(t *testing.T, r *Redactor, form, input string) {
	t.Helper()
	want := r.Redact(input)
	if strings.Contains(want, canary) || want != r.RedactDiagnostic(input) {
		t.Fatalf(
			"%s: one-shot APIs did not agree on masking %q: %q / %q",
			form,
			input,
			want,
			r.RedactDiagnostic(input),
		)
	}
	for _, newStream := range []func(*Redactor) *Stream{NewStream, NewDiagnosticStream} {
		assertCredentialStreamCuts(t, newStream(r), input, want)
	}
}

func assertCredentialStreamCuts(t *testing.T, stream *Stream, input, want string) {
	t.Helper()
	for split := 0; split <= len(input); split++ {
		got := stream.RedactChunk(
			input[:split],
		) + stream.RedactChunk(
			input[split:],
		) + stream.Flush()
		if got != want {
			t.Fatalf("%q split at %d: got %q, want %q", input, split, got, want)
		}
	}
	var got strings.Builder
	for i := range len(input) {
		got.WriteString(stream.RedactChunk(input[i : i+1]))
	}
	got.WriteString(stream.Flush())
	if got.String() != want {
		t.Fatalf("%q bytewise: got %q, want %q", input, got.String(), want)
	}
}

func assertNoCanary(t *testing.T, label string, outputs ...string) {
	t.Helper()
	for _, output := range outputs {
		if strings.Contains(output, canary) {
			t.Errorf("%s leaked: %q", label, output)
		}
	}
}

func TestCredentialFieldsAgreeAcrossTextAndStructuredPaths(t *testing.T) {
	r := New(Options{Mask: hiddenMask})
	for _, name := range slices.Concat(pinnedCredentialFields, pinnedStructuredMarkers) {
		t.Run(name, func(t *testing.T) {
			assertExactCredentialField(t, r, name)
		})
	}
}

func assertExactCredentialField(t *testing.T, r *Redactor, name string) {
	t.Helper()
	if mask, ok := r.MaskCredentialField(strings.ToUpper(name)); !ok || mask != hiddenMask {
		t.Errorf("MaskCredentialField(%q) = %q, %v", name, mask, ok)
	}
	if got := r.RedactField(strings.ToLower(name), canary); got != hiddenMask {
		t.Errorf("RedactField(%q) = %q, want %q", name, got, hiddenMask)
	}
	document := `{"outer":{"` + name + `":"` + canary + `"},"list":[{"` + name + `":"` + canary + `"}]}`
	got := r.Redact(document)
	if strings.Contains(got, canary) || !strings.Contains(got, hiddenMask) {
		t.Errorf("JSON key %q: %q", name, got)
	}
	if got := r.Redact(name + ": " + canary); got != name+": HIDDEN" {
		t.Errorf("header %q: %q", name, got)
	}
}

func TestStructuredFieldsDoNotUseSubstringMatching(t *testing.T) {
	r := New(Options{Mask: hiddenMask})
	for _, name := range []string{"auth", "author", "authority", "HTTP_AUTH", "x_auth_token", "access-key"} {
		if _, ok := r.MaskCredentialField(name); ok || r.RedactField(name, canary) != canary {
			t.Errorf("structured field %q should match exact names only", name)
		}
	}
	data := []byte(`{"password":"` + canary + `","x_auth_token":"public"}`)
	got, ok := r.SanitizeJSON(data).(map[string]any)
	if !ok || got["password"] != hiddenMask || got["x_auth_token"] != "public" {
		t.Errorf("structured JSON should match exact names only: %v", got)
	}
}

func TestFoldedCredentialHeadersAreMaskedInDiagnostics(t *testing.T) {
	r := New(Options{})
	for _, name := range credentialNameCases() {
		t.Run(name, func(t *testing.T) {
			input := "before\n" + name + ":\n  " + canary + "\n  " + canary + "-more\nafter\n"
			stream := NewDiagnosticStream(r)
			got := stream.RedactChunk(input) + stream.Flush()
			if strings.Contains(got, canary) || !strings.HasSuffix(got, "after\n") {
				t.Errorf("folded stream: %q", got)
			}
			assertNoCanary(t, "folded one shot", r.RedactDiagnostic(input))
		})
	}
}

func TestEmptyCredentialHeaderInsideAFoldKeepsItsBearerValue(t *testing.T) {
	r := New(Options{})
	for _, outer := range []string{cookieField, "Authorization", "X-Api-Key"} {
		for _, inner := range pinnedCredentialFields {
			input := outer + ": session=fixture\n  " + inner + ":\nBearer " + canary +
				"\n  more\n" + inner + ":\r\nBasic " + canary + "\npublic\n"
			stream := NewDiagnosticStream(r)
			streamed := stream.RedactChunk(input) + stream.Flush()
			assertNoCanary(t, outer+" then "+inner, r.RedactDiagnostic(input), streamed)
			if !strings.HasSuffix(r.RedactDiagnostic(input), "public\n") {
				t.Errorf("%s then %s hid the public tail", outer, inner)
			}
		}
	}
}

func TestQuotedMembersMaskOnlyTheirValueAndStayStable(t *testing.T) {
	r := New(Options{})
	for input, want := range map[string]string{
		`{"a":1,"Cookie":"` + canary + `","public":"keep" trailing`: `{"a":1,"Cookie":***,"public":"keep" trailing`,
		`x {'X-Api-Key': '` + canary + `', 'public': 'keep'`:        `x {'X-Api-Key': ***, 'public': 'keep'`,
		`{"Cookie": "a\"b` + canary + `", "public": 1 !`:            `{"Cookie": ***, "public": 1 !`,
		`{"Cookie": ` + canary + `, "public": 1`:                    `{"Cookie": ***`,
		`{"Cookie": "a" ` + canary + ` b`:                           `{"Cookie": ***`,
		`{"Cookie":"***"` + canary:                                  maskedCookie,
		`{"Cookie":"x" , "public": 1 !`:                             `{"Cookie":*** , "public": 1 !`,
		`{"Cookie":"***","public":"keep" !`:                         `{"Cookie":"***","public":"keep" !`,
		maskedCookie:                                                maskedCookie,
	} {
		got := r.Redact(input)
		if got != want {
			t.Errorf("Redact(%q) = %q, want %q", input, got, want)
		}
		again := r.Redact(got)
		if again != got {
			t.Errorf("second pass over %q gave %q", got, again)
		}
	}
}

func TestOrdinaryLinesWithCredentialWordsAreUnchanged(t *testing.T) {
	r := New(Options{})
	for _, line := range []string{
		"cookie jar is ready",
		"cookiejar is ready",
		"author: public",
		"authority=example.com",
		"X-Request-Id: abc123",
		`{"prompt":"password","request_id":"public"}`,
		`{"pr\u00e9fixe_author":"public","request_id":"pr\u00e9fixe_token"}`,
		"pr\u00e9fixe_author=pr\u00e9fixe_token",
		"Authorizations pending: 3",
		"prefix {\"public\":\"value\"} suffix",
	} {
		if got := r.Redact(line); got != line || r.RedactDiagnostic(line) != line {
			t.Errorf("%q changed to %q / %q", line, got, r.RedactDiagnostic(line))
		}
		for _, stream := range []*Stream{NewStream(r), NewDiagnosticStream(r)} {
			assertCredentialStreamCuts(t, stream, line, line)
		}
	}
}

func TestChainsOfEmptyCredentialHeadersInsideFoldsStayLinear(t *testing.T) {
	r := New(Options{})
	for _, unit := range []string{
		"Cookie:\n  X-Api-Key:\nBearer x\n  ",
		"Authorization: a\n  Authorization:\nBearer b\n  ",
		"X-Api-Key:\n  Cookie:\n  Cookie:\nBearer z\n",
	} {
		shape := diagnosticFoldShape{unit: unit}
		got := r.RedactDiagnostic(shape.input(1 << 20))
		if strings.Contains(got, "Bearer") {
			t.Errorf("%q left a Bearer value in the output", unit)
		}
		assertDiagnosticFoldGrowth(t, r.RedactDiagnostic, shape)
	}
}

func TestQuotedMembersWithEscapedOrUnframedValuesAreMasked(t *testing.T) {
	r := New(Options{})
	for _, input := range []string{
		`log {\"Cookie\": \"a\\\"b` + canary + `\", \"public\": 1} end`,
		`log {\"Cookie\":\"` + canary + `\"} end`,
		`{"Cookie"=` + canary + `}`,
		`{"Cookie" = "` + canary + `", "public": 1}`,
		`{'X-Api-Key'=\"` + canary + `\"}`,
		`{"Cookie":"x" ` + canary,
		`{"Cookie":*** ` + canary,
		`{"Cookie":***` + canary,
		`{"Cookie":***,` + canary + `}`,
		`{"Cookie":***, "Authorization": "` + canary + `" !`,
		`{"Cookie":***,"X-Api-Key":"` + canary + `", "a": 1 !`,
	} {
		plain, diagnostic := NewStream(r), NewDiagnosticStream(r)
		streamed := plain.RedactChunk(input) + plain.Flush()
		streamedDiagnostic := diagnostic.RedactChunk(input) + diagnostic.Flush()
		assertNoCanary(t, input, r.Redact(input), r.RedactDiagnostic(input))
		assertNoCanary(t, input, streamed, streamedDiagnostic)
	}
}

func TestQuotedMembersWithValuesOnTheNextLineAreMaskedInDiagnostics(t *testing.T) {
	r := New(Options{})
	for _, name := range pinnedCredentialFields {
		input := "before\n{\"" + name + "\":\n  \"" + canary + "\"\n  " + canary + "-more\nafter\n"
		stream := NewDiagnosticStream(r)
		got := stream.RedactChunk(input) + stream.Flush()
		assertNoCanary(t, name, got, r.RedactDiagnostic(input))
		if !strings.HasSuffix(got, "after\n") {
			t.Errorf("%s hid the public tail: %q", name, got)
		}
	}
}

func TestLongFinalContinuationAfterEnclosedMembersStaysLinear(t *testing.T) {
	r := New(Options{})
	for _, unit := range []string{`"Cookie":"x" `, "Cookie: x ", "Cookie:\n  "} {
		shape := diagnosticFoldShape{
			prefix: "Authorization:\n  ",
			unit:   unit,
			suffix: "Cookie:\nBearer " + canary + "\n",
		}
		assertNoCanary(t, unit, r.RedactDiagnostic(shape.input(1<<20)))
		assertDiagnosticFoldGrowth(t, r.RedactDiagnostic, shape)
	}
}

type diagnosticFoldShape struct {
	prefix, unit, suffix string
}

func (s diagnosticFoldShape) input(size int) string {
	return s.withRepeats(size / len(s.unit))
}

func (s diagnosticFoldShape) withRepeats(repeats int) string {
	return s.prefix + strings.Repeat(s.unit, repeats) + s.suffix
}

func assertDiagnosticFoldGrowth(
	t *testing.T,
	redact func(string) string,
	shape diagnosticFoldShape,
) {
	t.Helper()
	const maxGrowth = 6
	repeats := (32 << 10) / len(shape.unit)
	short, long := shape.withRepeats(repeats), shape.withRepeats(4*repeats)
	var ratios [5]float64
	for i := range ratios {
		var shortTime, longTime time.Duration
		// Alternate the order to reduce bias from warm-up or changing runner load.
		if i%2 == 0 {
			shortTime, longTime = timeRedaction(redact, short), timeRedaction(redact, long)
		} else {
			longTime, shortTime = timeRedaction(redact, long), timeRedaction(redact, short)
		}
		ratios[i] = float64(longTime) / float64(shortTime)
	}
	slices.Sort(ratios[:])
	median := ratios[len(ratios)/2]
	t.Logf("%q: median %.2fx time for 4x repeated data", shape.unit, median)
	if median > maxGrowth {
		t.Errorf("%q: median time grew %.2fx, want at most %dx", shape.unit, median, maxGrowth)
	}
}

func timeRedaction(redact func(string) string, input string) time.Duration {
	start := time.Now()
	redact(input)
	return time.Since(start)
}

func TestEmptyQuotedMemberFoldsItsIndentedLinesInDiagnostics(t *testing.T) {
	r := New(Options{})
	input := "before\n{\"Cookie\": \"\"\n  " + canary + "\nafter\n"
	stream := NewDiagnosticStream(r)
	assertNoCanary(
		t,
		"empty quoted member",
		r.RedactDiagnostic(input),
		stream.RedactChunk(input)+stream.Flush(),
	)
}

func TestEmptyQuotedMemberAfterABareHeaderStillFoldsInTheStream(t *testing.T) {
	r := New(Options{})
	input := "Cookie: old, \"X-Api-Key\":\nBearer " + canary + "\npublic"
	for _, size := range []int{len(input), 7, 1} {
		stream := NewDiagnosticStream(r)
		var got strings.Builder
		for start := 0; start < len(input); start += size {
			got.WriteString(stream.RedactChunk(input[start:min(start+size, len(input))]))
		}
		got.WriteString(stream.Flush())
		assertNoCanary(t, "chunk size", got.String())
		if !strings.HasSuffix(got.String(), "public") {
			t.Errorf("chunk size %d hid the public tail: %q", size, got.String())
		}
	}
	assertNoCanary(t, oneShotName, r.RedactDiagnostic(input))
}

func TestHeaderTextInsideAQuotedCredentialKeepsTheFollowingMembers(t *testing.T) {
	r := New(Options{})
	input := `note {"Cookie":"tag Cookie: ` + canary + `","public":"keep"} !`
	want := `note {"Cookie":***,"public":"keep"} !`
	for label, got := range map[string]string{redactLabel: r.Redact(input), diagnosticLabel: r.RedactDiagnostic(input)} {
		if got != want {
			t.Errorf("%s = %q, want %q", label, got, want)
		}
	}
}

func TestRealHeaderAfterAQuotedCredentialWithHeaderTextIsMasked(t *testing.T) {
	r := New(Options{})
	input := `note {"Cookie":"Cookie: dummy"} Authorization: ` + canary
	for label, got := range map[string]string{redactLabel: r.Redact(input), diagnosticLabel: r.RedactDiagnostic(input)} {
		assertNoCanary(t, label, got)
		if !strings.HasPrefix(got, `note {"Cookie":***} Authorization:`) {
			t.Errorf("%s = %q", label, got)
		}
	}
}

func TestMaskFollowedByAQuoteWithoutAKeyIsPartOfTheSecret(t *testing.T) {
	r := New(Options{})
	for _, input := range []string{
		`note {"Cookie":***,"` + canary + `"}`,
		`note {"Cookie":***,'` + canary + `'}`,
		`note {"Cookie":***, "` + canary + `" , "x"}`,
	} {
		stream := NewStream(r)
		assertNoCanary(
			t,
			input,
			r.Redact(input),
			r.RedactDiagnostic(input),
			stream.RedactChunk(input)+stream.Flush(),
		)
	}
	keep := `note {"Cookie":***, "public": 1 !`
	if got := r.Redact(keep); got != keep {
		t.Errorf("%q changed to %q", keep, got)
	}
}

func TestBlanksAfterAnEmptyQuotedMemberDoNotHideItsFold(t *testing.T) {
	r := New(Options{})
	for _, input := range []string{
		"note {\"Cookie\": \"\" \n  " + canary + "\npublic",
		"note {'Cookie': '' \t\nBearer " + canary + "\npublic",
	} {
		stream := NewDiagnosticStream(r)
		got := r.RedactDiagnostic(input)
		assertNoCanary(t, input, got, stream.RedactChunk(input)+stream.Flush())
		if !strings.HasSuffix(got, "public") {
			t.Errorf("%q hid the public tail: %q", input, got)
		}
	}
}

func TestHeaderTextInsideAClosedQuotedValueDoesNotStartAStreamFold(t *testing.T) {
	r := New(Options{})
	input := "note {\"Cookie\":\"Cookie: " + canary + "\"}\n  public\n"
	stream := NewDiagnosticStream(r)
	got := stream.RedactChunk(input) + stream.Flush()
	assertNoCanary(t, "stream", got)
	if want := "note {\"Cookie\":***}\n  public\n"; got != want {
		t.Errorf("stream = %q, want %q", got, want)
	}
}

func TestEscapedEmptyMemberFoldsItsContinuationsInDiagnostics(t *testing.T) {
	r := New(Options{})
	for _, continuation := range []string{"  " + canary, "Bearer " + canary, "Basic " + canary} {
		input := "note {\\\"Cookie\\\":\\\"\\\" \t\r\n" + continuation + "\r\npublic"
		stream := NewDiagnosticStream(r)
		got := r.RedactDiagnostic(input)
		assertNoCanary(t, continuation, got, stream.RedactChunk(input)+stream.Flush())
		if !strings.HasSuffix(got, "public") {
			t.Errorf("%q hid the public tail: %q", input, got)
		}
	}
}

func TestClosedQuotedMemberDoesNotFoldTheNextIndentedLineInTheStream(t *testing.T) {
	r := New(Options{})
	input := "note \"Cookie\":\"synthetic\"\r\n  public\r\n"
	for _, size := range []int{len(input), 7, 1} {
		stream := NewDiagnosticStream(r)
		var got strings.Builder
		for start := 0; start < len(input); start += size {
			got.WriteString(stream.RedactChunk(input[start:min(start+size, len(input))]))
		}
		got.WriteString(stream.Flush())
		if want := "note \"Cookie\":***\r\n  public\r\n"; got.String() != want {
			t.Errorf("chunk size %d: %q, want %q", size, got.String(), want)
		}
	}
}

func TestMaskedMemberBeforeATerminalCommaStaysStable(t *testing.T) {
	r := New(Options{})
	for _, input := range []string{`note {"Cookie":"synthetic",}`, `note ["x", {"Cookie":"synthetic" , ]`} {
		first := r.Redact(input)
		if again := r.Redact(first); again != first {
			t.Errorf("%q gave %q, then %q", input, first, again)
		}
	}
}

func TestUnclosedMemberValuesFoldTheirContinuationsInDiagnostics(t *testing.T) {
	r := New(Options{})
	for _, head := range []string{
		`x "Cookie": session=scratch`,
		`x "Cookie": "truncated`,
		`x {\"Cookie\": \"truncated`,
		`x 'Cookie': session=scratch`,
	} {
		for _, lineBreak := range []string{"\r\n", "\n", "\r"} {
			input := head + lineBreak + "  " + canary + lineBreak + "public"
			one := r.RedactDiagnostic(input)
			assertNoCanary(t, head, one)
			for _, size := range []int{len(input), 7, 1} {
				stream := NewDiagnosticStream(r)
				var got strings.Builder
				for start := 0; start < len(input); start += size {
					got.WriteString(stream.RedactChunk(input[start:min(start+size, len(input))]))
				}
				got.WriteString(stream.Flush())
				assertNoCanary(t, head, got.String())
			}
		}
	}
}

func TestMaskedMemberBeforeAnEscapedSiblingKeyStaysStable(t *testing.T) {
	r := New(Options{})
	input := `note {"Cookie":"x", \"public\": 1}`
	first := r.Redact(input)
	if again := r.Redact(first); again != first || !strings.Contains(first, `\"public\": 1`) {
		t.Errorf("%q gave %q, then %q", input, first, again)
	}
}

func TestMaskedMemberBeforeAnEscapedKeyWithAnEmbeddedQuoteStaysStable(t *testing.T) {
	r := New(Options{})
	input := `note {"Cookie":"x", \"pub\\\"lic\": 1}\n  public line`
	first := r.RedactDiagnostic(input)
	again := r.RedactDiagnostic(first)
	if again != first || !strings.Contains(first, `\"pub\\\"lic\": 1`) ||
		!strings.Contains(first, "public line") {
		t.Errorf("%q gave %q, then %q", input, first, again)
	}
}

func TestUnindentedSchemeLineAfterANonEmptyMemberIsKept(t *testing.T) {
	r := New(Options{})
	input := "x \"Cookie\": session=scratch\nBearer PUBLIC"
	one := r.RedactDiagnostic(input)
	stream := NewDiagnosticStream(r)
	two := stream.RedactChunk(input) + stream.Flush()
	for _, got := range []string{one, two} {
		if strings.Contains(got, "scratch") || !strings.Contains(got, "Bearer PUBLIC") {
			t.Errorf("%q gave %q", input, got)
		}
	}
}

func TestSchemeLineInsideAnOpenQuotedValueIsMasked(t *testing.T) {
	r := New(Options{})
	for _, head := range []string{`x "Authorization": "`, `x {\"Authorization\": \"`, `x 'Authorization': 'part`} {
		for _, lineBreak := range []string{"\n", "\r\n", "\r"} {
			input := head + lineBreak + "Bearer " + canary + "\"" + lineBreak + "public"
			one := r.RedactDiagnostic(input)
			stream := NewDiagnosticStream(r)
			two := stream.RedactChunk(input) + stream.Flush()
			for name, got := range map[string]string{oneShotName: one, streamName: two} {
				if strings.Contains(got, canary) || !strings.HasSuffix(got, "public") {
					t.Errorf("%s: %q gave %q", name, input, got)
				}
			}
		}
	}
}

func TestClosedEscapedMemberKeepsTheNextSchemeLine(t *testing.T) {
	r := New(Options{})
	for _, input := range []string{
		`x {\"Authorization\": \"` + canary + `\"}` + "\nBearer PUBLIC",
		`x {\"Authorization\": \"` + canary + `\"}` + "\r\nBearer PUBLIC",
		`x {\"Authorization\": \"a\\\"b` + canary + `\"}` + "\nBearer PUBLIC",
	} {
		one := r.RedactDiagnostic(input)
		stream := NewDiagnosticStream(r)
		two := stream.RedactChunk(input) + stream.Flush()
		for name, got := range map[string]string{oneShotName: one, streamName: two} {
			if strings.Contains(got, canary) || !strings.HasSuffix(got, "Bearer PUBLIC") {
				t.Errorf("%s: %q gave %q", name, input, got)
			}
		}
	}
}

func TestOpenEscapedValueWithAnEmbeddedQuoteStillMasksTheNextSchemeLine(t *testing.T) {
	r := New(Options{})
	input := `x {\"Authorization\": \"a\\\"b` + "\nBearer " + canary + `\"}`
	one := r.RedactDiagnostic(input)
	stream := NewDiagnosticStream(r)
	two := stream.RedactChunk(input) + stream.Flush()
	for name, got := range map[string]string{oneShotName: one, streamName: two} {
		if strings.Contains(got, canary) {
			t.Errorf("%s: %q gave %q", name, input, got)
		}
	}
}

const (
	oneShotName = "one shot"
	streamName  = "stream"
)

func TestFoldCoveringACredentialMemberStillFoldsItsOwnContinuation(t *testing.T) {
	r := New(Options{})
	input := `x {\"Authorization\": \"a\\\"b` + "\n" +
		`Bearer fixture, "Authorization": "open` + "\n" +
		"Bearer " + canary + `"` + "\npublic"
	one := r.RedactDiagnostic(input)
	stream := NewDiagnosticStream(r)
	two := stream.RedactChunk(input) + stream.Flush()
	for name, got := range map[string]string{oneShotName: one, streamName: two} {
		if strings.Contains(got, canary) || !strings.HasSuffix(got, "public") {
			t.Errorf("%s: %q gave %q", name, input, got)
		}
	}
}

func TestFoldFindsAnOpenMemberAfterAClosedOrBareOneOnTheLastCoveredLine(t *testing.T) {
	r := New(Options{})
	for _, middle := range []string{`"Cookie":"x"`, `"Cookie":x`} {
		input := "\"Cookie\":\"\nBearer " + middle + `, "Cookie":"` + "\nBearer " + canary + "\npublic"
		one := r.RedactDiagnostic(input)
		stream := NewDiagnosticStream(r)
		two := stream.RedactChunk(input) + stream.Flush()
		for name, got := range map[string]string{oneShotName: one, streamName: two} {
			if strings.Contains(got, canary) || !strings.HasSuffix(got, "public") {
				t.Errorf("%s: %q gave %q", name, input, got)
			}
		}
	}
}

func TestEmptyMemberBeforeADelimiterDoesNotFoldTheNextLine(t *testing.T) {
	r := New(Options{})
	for _, lineBreak := range []string{"\n", "\r\n", "\r"} {
		kept := "\"Cookie\":x, \"Cookie\":\"\"," + lineBreak + "Bearer public"
		stream := NewDiagnosticStream(r)
		if got := stream.RedactChunk(
			kept,
		) + stream.Flush(); !strings.HasSuffix(
			got,
			"Bearer public",
		) {
			t.Errorf("stream: %q gave %q", kept, got)
		}
		input := "\"Cookie\":\"" + lineBreak + "Bearer \"Cookie\":\"\", \"Cookie\":\"open" + lineBreak + "Bearer " + canary
		if got := r.RedactDiagnostic(input); strings.Contains(got, canary) {
			t.Errorf("one shot: %q gave %q", input, got)
		}
	}
}
