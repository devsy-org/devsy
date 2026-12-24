package redact

import (
	"encoding/json"
	"fmt"
	"math"
	"reflect"
	"strings"
	"testing"
)

const oracleCanary = "fake-canary-9d41"

func maskMembers(chunks ...string) string {
	masker := memberMasker{mask: (&Redactor{}).jsonMask()}
	var out strings.Builder
	for _, chunk := range chunks {
		out.WriteString(masker.write(chunk))
	}
	out.WriteString(masker.flush())
	return out.String()
}

func TestMemberMaskerMasksAtTheEndOfInput(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		`{"a":"it's","password":"` + oracleCanary + `"}`,
		`{"a":"don't","b":"won't","token":"` + oracleCanary + `"}`,
		`it's {"password":"` + oracleCanary + `"`,
		`'x {"api_key": "` + oracleCanary,
	} {
		if got := maskMembers(input); strings.Contains(got, oracleCanary) {
			t.Errorf("%q leaked: %q", input, got)
		}
		if got := maskMembers(input + "\n"); strings.Contains(got, oracleCanary) {
			t.Errorf("%q with a line break leaked: %q", input, got)
		}
	}
}

func TestMemberMaskerKeepsTextThatEndsInsideAKey(t *testing.T) {
	t.Parallel()
	for _, input := range []string{`{"pass`, `{'password'  `, `it's`, `"a" \t`, `{"password"`} {
		if got := maskMembers(input); got != input {
			t.Errorf("%q changed to %q", input, got)
		}
	}
}

func TestMemberMaskerAcceptsAnyJSONWhitespaceBeforeTheColon(t *testing.T) {
	t.Parallel()
	for _, gap := range []string{
		"\n", "\r\n", " \t\n ", strings.Repeat(" ", 760), strings.Repeat(" ", 761),
		strings.Repeat("\n ", 3000),
	} {
		input := `{"password"` + gap + `:"` + oracleCanary + `","public":"keep"}`
		got := maskMembers(input)
		if want := `{"password"` + gap + `:"***","public":"keep"}`; got != want {
			t.Errorf("gap of %d bytes: %q", len(gap), got)
		}
	}
}

func TestMemberMaskerKeepsTheLineBreakAfterAnUnterminatedString(t *testing.T) {
	t.Parallel()
	for _, lineBreak := range []string{"\n", "\r", "\r\n"} {
		input := `{"password":"` + oracleCanary + lineBreak + "next record"
		if got, want := maskMembers(
			input,
		), `{"password":"***"`+lineBreak+"next record"; got != want {
			t.Errorf("%q gave %q", input, got)
		}
	}
}

// oracleRand is a small deterministic generator, so the documents are the
// same on every run.
type oracleRand struct{ state uint64 }

func (r *oracleRand) Intn(n int) int {
	r.state ^= r.state << 13
	r.state ^= r.state >> 7
	r.state ^= r.state << 17
	return int(r.state>>33) % n
}

type oracleDocument struct {
	rng *oracleRand
}

var (
	oracleCredentialKeys = []string{
		"password",
		"refresh_token",
		"api_key",
		"client_secret",
		"private_key",
	}
	oraclePublicKeys = []string{"name", "a", "note", "it's", "count", "path"}
)

func (g oracleDocument) key(sensitive bool) (spelling, decoded string) {
	names := oraclePublicKeys
	if sensitive {
		names = oracleCredentialKeys
	}
	decoded = names[g.rng.Intn(len(names))]
	spelling = decoded
	if g.rng.Intn(4) == 0 {
		spelling = fmt.Sprintf(`\u%04x`, decoded[0]) + decoded[1:]
	}
	if strings.Contains(spelling, "'") && g.rng.Intn(2) == 0 {
		spelling = strings.ReplaceAll(spelling, "'", `\u0027`)
	}
	return spelling, decoded
}

func (g oracleDocument) scalar() (text string, value any) {
	switch g.rng.Intn(6) {
	case 0:
		return "42", float64(42)
	case 1:
		return "true", true
	case 2:
		return "-0.5", -0.5
	case 3:
		return `"it's \"quoted\" don't"`, `it's "quoted" don't`
	case 4:
		return `"ordinary"`, "ordinary"
	default:
		return `"won't"`, "won't"
	}
}

func (g oracleDocument) object(depth int) (text string, value map[string]any, want map[string]any) {
	value, want = map[string]any{}, map[string]any{}
	var members []string
	for range 1 + g.rng.Intn(4) {
		sensitive := g.rng.Intn(3) == 0
		spelling, decoded := g.key(sensitive)
		if _, seen := value[decoded]; seen {
			continue
		}
		valueText, v, w := g.value(depth)
		value[decoded], want[decoded] = v, w
		if memberCredentialName(decoded) {
			want[decoded] = defaultMask
		}
		members = append(members, `"`+spelling+`"`+g.gap()+":"+g.gap()+valueText)
	}
	return "{" + strings.Join(members, g.separator()) + "}", value, want
}

func (g oracleDocument) value(depth int) (text string, value, want any) {
	if depth > 0 && g.rng.Intn(3) == 0 {
		if g.rng.Intn(2) == 0 {
			text, value, want := g.object(depth - 1)
			return text, value, want
		}
		item, v, w := g.object(depth - 1)
		const quoted = `"'","it's \"q\" '"`
		head := []any{"'", `it's "q" '`}
		return "[" + quoted + "," + g.gap() + item + "," + g.gap() + "1]",
			append(append([]any{}, head...), v, float64(1)),
			append(append([]any{}, head...), w, float64(1))
	}
	text, value = g.scalar()
	return text, value, value
}

func (g oracleDocument) gap() string {
	return []string{"", " ", "\n  ", "\t", "\r\n"}[g.rng.Intn(5)]
}

func (g oracleDocument) separator() string {
	return "," + g.gap()
}

func TestMemberMaskerAgreesWithATreeOracle(t *testing.T) {
	t.Parallel()
	rng := &oracleRand{state: 88172645463325252}
	generator := oracleDocument{rng: rng}
	for i := range 6000 {
		text, _, want := generator.object(3)
		for _, tail := range []string{"", "\n"} {
			input := text + tail
			chunks := []string{input}
			if i%2 == 1 {
				cut := rng.Intn(len(input) + 1)
				chunks = []string{input[:cut], input[cut:]}
			}
			got := maskMembers(chunks...)
			var decoded map[string]any
			if err := json.Unmarshal([]byte(got), &decoded); err != nil {
				t.Fatalf("input %q gave invalid JSON %q: %v", input, got, err)
			}
			if !reflect.DeepEqual(decoded, want) {
				t.Fatalf("input %q\n got %q\nwant %v", input, got, want)
			}
		}
	}
}

func FuzzMemberMaskerIgnoresChunkEdges(f *testing.F) {
	for _, seed := range []string{
		`{"a":"it's","password":"x"}`, "{\"password\"\n:\"x\"}\n", `"token": 'a' "key":[1,{"x":"y"}]`,
	} {
		f.Add(seed, 3)
	}
	f.Add("ab", math.MinInt)
	f.Fuzz(func(t *testing.T, input string, cut int) {
		cut %= len(input) + 1
		if cut < 0 {
			cut = -cut
		}
		if whole, split := maskMembers(
			input,
		), maskMembers(
			input[:cut],
			input[cut:],
		); whole != split {
			t.Fatalf("whole %q, split at %d %q", whole, cut, split)
		}
	})
}

func TestMemberMaskerReadsQuotesInPublicStringValuesAsText(t *testing.T) {
	t.Parallel()
	for _, gap := range []string{"", strings.Repeat(" ", 770), strings.Repeat(" ", 2000)} {
		for _, input := range []string{
			`{"a":"'","password":"'` + gap + oracleCanary + `"}`,
			`{"a":"'","auth":"':` + oracleCanary + `"}`,
			`{"a'b":"x'y","token":"` + oracleCanary + `"}`,
			`{"a"` + gap + `:"'","password":"` + oracleCanary + `"}`,
		} {
			for _, cut := range []int{0, len(input) / 2, len(input)} {
				if got := maskMembers(
					input[:cut],
					input[cut:],
				); strings.Contains(
					got,
					oracleCanary,
				) {
					t.Errorf(
						"%d byte gap, cut %d: %q leaked: %q",
						len(gap),
						cut,
						input[:min(40, len(input))],
						got,
					)
				}
			}
		}
	}
}

func TestMemberMaskerKeepsTheLineBreakAfterABackslashInAnUnterminatedValue(t *testing.T) {
	t.Parallel()
	for _, lineBreak := range []string{"\n", "\r\n", "\r"} {
		input := "\"password\":\"" + oracleCanary + "\\" + lineBreak + "next record" + lineBreak
		want := "\"password\":\"***\"" + lineBreak + "next record" + lineBreak
		for cut := range len(input) + 1 {
			if got := maskMembers(input[:cut], input[cut:]); got != want {
				t.Fatalf("cut %d of %q: %q, want %q", cut, input, got, want)
			}
		}
	}
}

func TestMemberMaskerKeepsAQuoteInAnArrayStringInsideThatString(t *testing.T) {
	t.Parallel()
	for _, input := range []string{
		`["'':'",{"auth":"` + oracleCanary + `"}]`,
		`{"a":["'"],"auth":"':` + oracleCanary + `"}`,
		`{"a":["x'","y'"],"password":"` + oracleCanary + `"}`,
		`['"', {'token': '` + oracleCanary + `'}]`,
		`it's "fine" and they're "ok" {"secret":"` + oracleCanary + `"}`,
	} {
		for cut := range len(input) + 1 {
			if got := maskMembers(input[:cut], input[cut:]); strings.Contains(got, oracleCanary) {
				t.Fatalf("cut %d of %q leaked: %q", cut, input, got)
			}
		}
	}
}

func TestMemberMaskerStillMasksAMemberInsideAQuotedString(t *testing.T) {
	t.Parallel()
	input := `body='{"password":"` + oracleCanary + `"}' done`
	if got := maskMembers(
		input,
		"",
	); strings.Contains(got, oracleCanary) ||
		!strings.HasSuffix(got, "' done") {
		t.Errorf("%q gave %q", input, got)
	}
}

func TestMemberMaskerReadsAQuoteAfterProseAsTextAndAnArrayStringAsAString(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 64)
	for _, input := range []string{
		`it's {'password':'` + oracleCanary + `'}`,
		`it's a dog's {"password":"` + oracleCanary + `"}`,
		`screen 27" ` + long + ` {"password":"` + oracleCanary + `"}`,
		`it's ` + long + ` {'password':'` + oracleCanary + `'}`,
		`["` + long + `'':'",{"auth":"` + oracleCanary + `"}]`,
		`["` + long + `\\\"'':'",{"auth":"` + oracleCanary + `"}]`,
		`{"a":["` + long + `'"],"auth":"':` + oracleCanary + `"}`,
	} {
		for cut := range len(input) + 1 {
			if got := maskMembers(input[:cut], input[cut:]); strings.Contains(got, oracleCanary) {
				t.Fatalf("cut %d of %q leaked: %q", cut, input, got)
			}
		}
		if got := maskMembers(input, ""); !strings.Contains(got, "***") {
			t.Errorf("%q kept no mask: %q", input, got)
		}
	}
}

func TestMemberMaskerEndsAnOverCapStringAtItsRealClosingQuote(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("a", 64)
	object := `{"auth":"` + oracleCanary + `"}`
	for _, input := range []string{
		`["` + long + `''\",",` + object + `]`,
		`["` + long + "\\\n" + object,
		`["` + long + "\\\r" + object,
		`["` + long + "\\\r\n" + object,
		`'tis {'password':'` + oracleCanary + `'}`,
		`wait, 'tis {'password':'` + oracleCanary + `'}`,
	} {
		for cut := range len(input) + 1 {
			if got := maskMembers(input[:cut], input[cut:]); strings.Contains(got, oracleCanary) {
				t.Fatalf("cut %d of %q leaked: %q", cut, input, got)
			}
		}
		if got := maskMembers(input, ""); !strings.Contains(got, "***") {
			t.Errorf("%q kept no mask: %q", input, got)
		}
	}
}

func TestMemberMaskerTreatsAClosedOverLongKeyAsAPublicKey(t *testing.T) {
	t.Parallel()
	k := `"'':'\u0061` + strings.Repeat("a", 60) + `"`
	object := `{"auth":"` + oracleCanary + `"}`
	for _, input := range []string{
		`{` + k + `:0,"auth":"` + oracleCanary + `"}`,
		`[` + k + strings.Repeat(" ", 699) + `,` + object + `]`,
		`[` + k + strings.Repeat(" ", 800) + `,` + object + `]`,
		`{` + k + strings.Repeat(" ", 800) + `:"x",` + `"auth":"` + oracleCanary + `"}`,
	} {
		want := strings.Replace(input, `"`+oracleCanary+`"`, `"***"`, 1)
		for cut := range len(input) + 1 {
			if got := maskMembers(input[:cut], input[cut:]); got != want {
				t.Fatalf("cut %d of %q: %q, want %q", cut, input, got, want)
			}
		}
	}
}

func TestMemberMaskerReadsAnOverLongArrayStringAfterLongBlanks(t *testing.T) {
	t.Parallel()
	run := `"'auth':'` + oracleCanary + `\u0061` + strings.Repeat("a", 54) + `"`
	for _, input := range []string{
		`[` + run + strings.Repeat(" ", 800) + `]`,
		`["x", ` + run + strings.Repeat(" ", 800) + `]`,
		`[` + run + strings.Repeat(" ", 800) + `,"y"]`,
	} {
		for cut := range len(input) + 1 {
			got := maskMembers(input[:cut], input[cut:])
			if strings.Contains(got, oracleCanary) || !strings.Contains(got, "***") {
				t.Fatalf("cut %d of %q: %q", cut, input, got)
			}
		}
	}
}

func TestMemberMaskerKeepsReplayStateAndObjectKeysApart(t *testing.T) {
	t.Parallel()
	blanks := strings.Repeat(" ", 800)
	long := strings.Repeat("a", 65)
	arrayInput := `['\u0061["` + long + `'` + blanks + `,{"auth":"` + oracleCanary + `"}]`
	for cut := range len(arrayInput) + 1 {
		if got := maskMembers(
			arrayInput[:cut],
			arrayInput[cut:],
		); strings.Contains(
			got,
			oracleCanary,
		) {
			t.Fatalf("cut %d of the array input leaked: %q", cut, got)
		}
	}
	for _, head := range []string{`{`, `{"z":1,`, "{\n  "} {
		input := head + `"'auth':'x'\u0061` + long + `"` + blanks + `:"keep","auth":"` + oracleCanary + `"}`
		want := strings.Replace(input, `"`+oracleCanary+`"`, `"***"`, 1)
		for cut := range len(input) + 1 {
			if got := maskMembers(input[:cut], input[cut:]); got != want {
				t.Fatalf("cut %d of %q: %q, want %q", cut, input, got, want)
			}
		}
	}
}

func TestMemberMaskerKeepsBracketsInAnOverLongStringOutOfTheContainers(t *testing.T) {
	t.Parallel()
	blanks := strings.Repeat(" ", 800)
	long := strings.Repeat("a", 65)
	run := `"'auth':'` + oracleCanary + `\u0061` + strings.Repeat("a", 54) + `"`
	forward := `["` + long + `{",` + run + blanks + `]`
	for cut := range len(forward) + 1 {
		if got := maskMembers(forward[:cut], forward[cut:]); strings.Contains(got, oracleCanary) {
			t.Fatalf("cut %d of the forward input leaked: %q", cut, got)
		}
	}
	reverse := `{"z":["` + long + `]]"],` + run + blanks + `:"keep","auth":"` + oracleCanary + `"}`
	want := strings.Replace(reverse, `,"auth":"`+oracleCanary+`"`, `,"auth":"***"`, 1)
	for cut := range len(reverse) + 1 {
		if got := maskMembers(reverse[:cut], reverse[cut:]); got != want {
			t.Fatalf("cut %d of the reverse input: %q, want %q", cut, got, want)
		}
	}
}

func requireNoCanaryAtEveryCut(t *testing.T, label, input string) {
	t.Helper()
	for cut := range len(input) + 1 {
		if got := maskMembers(input[:cut], input[cut:]); strings.Contains(got, oracleCanary) {
			t.Fatalf("%s cut %d leaked: %q", label, cut, got)
		}
	}
}

func requireExactAtEveryCut(t *testing.T, label, input, want string) {
	t.Helper()
	for cut := range len(input) + 1 {
		if got := maskMembers(input[:cut], input[cut:]); got != want {
			t.Fatalf("%s cut %d: %q, want %q", label, cut, got, want)
		}
	}
}

func TestMemberMaskerKeepsBracketsBeforeALineBreakOutOfTheContainers(t *testing.T) {
	t.Parallel()
	blanks := strings.Repeat(" ", 800)
	a := strings.Repeat("a", 64)
	run := `"'auth':'` + oracleCanary + `\u0061` + strings.Repeat("a", 54) + `"`
	for _, br := range []string{"\n", "\r", "\r\n"} {
		requireNoCanaryAtEveryCut(t, "forward", `["`+a+`'{`+br+`,`+run+blanks+`]`)
		requireNoCanaryAtEveryCut(t, "closed inner", `["`+a+`'{'`+br+`,`+br+run+blanks+`]`)
		reverse := `{"z":["` + a + `']]` + br + `],` + run + blanks + `:"keep","auth":"` + oracleCanary + `"}`
		want := strings.Replace(reverse, `,"auth":"`+oracleCanary+`"`, `,"auth":"***"`, 1)
		requireExactAtEveryCut(t, "reverse", reverse, want)
	}
}
