package redact

import (
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
)

const (
	framingValue = "Q9Fixture"
	framingTail  = "fixtureContinuation"
	logPrefix    = "log "
)

func TestEscapedBareHeaderFoldsIndentedValue(t *testing.T) {
	r := New(Options{})
	for _, name := range []string{`\uD801\uDC00_token`, `\u0041_token`, `A_token`} {
		head := "msg " + name + `: "` + framingValue + `"`
		tail := "\r\n \t" + framingValue + "\r\npublic"
		masked := "msg " + name + ": ***"
		checkNestedSpans(t, r, head+tail, [3]string{
			masked + tail, masked + "\r\npublic", masked + "\r\n***\r\npublic",
		})
	}
}

func TestBareMaskDoesNotIntroduceDeepSibling(t *testing.T) {
	const q = `\\\"`
	for _, mask := range []string{defaultMask, "HIDDEN"} {
		r := New(Options{Mask: mask})
		for _, head := range []string{`msg "Cookie":`, "msg " + q + "Cookie" + q + ":"} {
			tail := ", " + q + "public" + q + ":" + q + framingValue + q
			want := head + mask
			checkNestedSpans(t, r, want+tail, [3]string{want, want, want})
			checkNestedSpans(t, r, want, [3]string{want, want, want})
			checkFramedMaskFeedback(t, r, head, " "+tail)
		}
	}
}

func checkFramedMaskFeedback(t *testing.T, r *Redactor, head, sibling string) {
	t.Helper()
	want := head + `"` + r.Mask() + `"` + sibling
	for _, value := range []string{`"fixture"`, `""`} {
		checkNestedSpans(t, r, head+value+sibling, [3]string{want, want, want})
	}
	checkNestedSpans(t, r, want, [3]string{want, want, want})
}

func TestShortEscapesInQuotedCredentialNames(t *testing.T) {
	r := New(Options{})
	for _, test := range []struct {
		name string
		mask bool
	}{
		{`user\tpassword`, true},
		{`a\/token`, true},
		{`pass\tphrase`, true},
		// Like their Unicode escapes, these break the name instead of joining its parts.
		{`pass\nword`, false},
		{`pass\rword`, false},
		{`pass\bword`, false},
		{`pass\fword`, false},
		{`pass\"word`, false},
		{`pass\\word`, false},
	} {
		for _, prefix := range []string{"", logPrefix} {
			checkShortNameEscape(t, r, prefix+`{"`+test.name+`":`, test.mask)
		}
	}
}

func checkShortNameEscape(t *testing.T, r *Redactor, label string, mask bool) {
	t.Helper()
	input := label + `"` + framingValue + `"}`
	want := input
	if mask {
		if strings.HasPrefix(label, logPrefix) {
			want = label + `***}`
		} else {
			want = strings.ReplaceAll(label, `\/`, "/") + `"***"}`
		}
	}
	checkNestedSpans(t, r, input, [3]string{want, want, want})
}

func TestNewOuterMemberPreservesInnerFold(t *testing.T) {
	r := New(Options{})
	for _, test := range []struct {
		head, tail    string
		plain, stream bool
	}{
		{`"jwt":"password: Q9Fixture"`, "\r\n  " + framingTail, false, true},
		{`"jwt":"auth=Q9Fixture"`, "\n\t" + framingTail, false, true},
		{`"jwt":"\"auth\":\"Q9Fixture\""`, "\r\t" + framingTail, false, true},
		{`"jwt":"\"auth\":\"Q9Fixture" unrelated`, "\r\nBearer " + framingTail, false, true},
		{`"jwt":"token: Q9Fixture","public":"` + framingTail + `"`, "\r\n  next", true, true},
		{`{"jwt":"password: Q9Fixture"}`, "\r\n  " + framingTail, false, false},
	} {
		checkInnerFold(t, r, test.head+test.tail+"\r\npublic", [2]bool{test.plain, test.stream})
	}
}

func checkInnerFold(t *testing.T, r *Redactor, input string, masked [2]bool) {
	t.Helper()
	want := framingOutputs(r, input)
	for i, output := range want {
		maskTail := [4]bool{masked[0], true, masked[0], masked[1]}[i]
		if strings.Contains(output, framingValue) ||
			strings.Contains(output, framingTail) == maskTail {
			t.Fatalf("output %d for %q: %q, mask tail = %v", i, input, output, maskTail)
		}
	}
	checkNestedStream(t, NewStream(r), input, want[2])
	checkNestedStream(t, NewDiagnosticStream(r), input, want[3])
}

var overlapNewNames = []string{
	nameJWT, namePassphrase, "myauth", "user auth", nameSlashToken, "db_passphrase", "x:jwt",
}

func TestNewNamesOverlapCorpus(t *testing.T) {
	r := New(Options{})
	outerNames := append(slices.Clone(overlapNewNames), "token", cookieField)
	innerNames := append(slices.Clone(overlapNewNames), "token", "password", nameAuth, cookieField)
	extended := os.Getenv("REDACT_EXTENDED") == "1"
	for i, outer := range outerNames {
		inners := innerNames
		if !extended {
			inners = []string{
				innerNames[i],
				innerNames[len(innerNames)-2],
				innerNames[len(innerNames)-3],
			}
		}
		for _, inner := range inners {
			checkOverlapPair(t, r, [2]string{outer, inner}, extended)
		}
	}
}

func checkOverlapPair(t *testing.T, r *Redactor, names [2]string, extended bool) {
	t.Helper()
	styles := []string{
		names[1] + ": " + framingValue,
		names[1] + "=" + framingValue,
		strconv.Quote(names[1]) + `:"` + framingValue + `"`,
		"'" + names[1] + "':'" + framingValue + "'",
	}
	for depth := range 7 {
		for style, inner := range styles {
			opts := overlapOptions{
				depth: depth, extended: extended, priorFold: nestedPriorFold(names, style),
			}
			checkOverlapLines(t, r, [2]string{names[0], inner}, opts)
		}
	}
}

func nestedPriorFold(names [2]string, style int) bool {
	if !slices.Contains(overlapNewNames, names[0]) {
		return false
	}
	switch names[1] {
	case "token", nameAuth, "password", cookieField:
		return true
	case "user auth", nameSlashToken:
		return style < 2
	}
	return false
}

type overlapOptions struct {
	depth     int
	extended  bool
	priorFold bool
}

func checkOverlapLines(t *testing.T, r *Redactor, names [2]string, opts overlapOptions) {
	t.Helper()
	heads := []string{strconv.Quote(names[0]) + ":" + strconv.Quote(names[1])}
	if opts.extended {
		heads = append(heads, "{"+heads[0]+"}", "msg "+heads[0])
	}
	for _, head := range heads {
		for i, tail := range []string{
			"\n  " + framingTail, "\r\n  " + framingTail, "\r\t" + framingTail,
			`,"public":"` + framingTail + "\"\r\n  next",
		} {
			input := escapeLevels(head, opts.depth) + tail + "\r\npublic"
			maskTail := overlapTailMask(opts, i == 3, strings.HasPrefix(head, "{"))
			checkOverlapCanary(t, r, input, maskTail)
		}
	}
}

func framingOutputs(r *Redactor, input string) [4]string {
	return [4]string{
		r.Redact(input), r.RedactDiagnostic(input),
		redactWholeStream(NewStream(r), input), redactWholeStream(NewDiagnosticStream(r), input),
	}
}

func overlapTailMask(opts overlapOptions, sibling, wrapped bool) [4]bool {
	if !opts.priorFold {
		return [4]bool{}
	}
	return [4]bool{sibling, true, sibling, sibling || !wrapped || opts.depth != 0}
}

func checkOverlapCanary(t *testing.T, r *Redactor, input string, maskTail [4]bool) {
	t.Helper()
	want := framingOutputs(r, input)
	for i, output := range want {
		if strings.Contains(output, framingValue) {
			t.Fatalf("output %d for %q exposed the credential: %q", i, input, output)
		}
		if maskTail[i] && strings.Contains(output, framingTail) {
			t.Fatalf("output %d for %q exposed the continuation: %q", i, input, output)
		}
	}
	checkOverlapChunks(t, NewStream(r), input, want[2])
	checkOverlapChunks(t, NewDiagnosticStream(r), input, want[3])
}

func checkOverlapChunks(t *testing.T, stream *Stream, input, want string) {
	t.Helper()
	if len(input) <= 120 {
		checkNestedStream(t, stream, input, want)
		return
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

func TestNewNamesFoldValueShapes(t *testing.T) {
	r := New(Options{Mask: "HIDDEN"})
	names := []string{nameJWT}
	if os.Getenv("REDACT_EXTENDED") == "1" {
		names = overlapNewNames
	}
	for _, name := range names {
		for depth := range 7 {
			label := "msg " + escapeLevels(strconv.Quote(name)+": ", depth)
			checkFoldValueShapes(t, r, label, depth)
		}
	}
}

func checkFoldValueShapes(t *testing.T, r *Redactor, label string, depth int) {
	t.Helper()
	for _, test := range []struct {
		value string
		folds bool
	}{
		{"", true}, {`""`, true}, {`"open`, true}, {`"closed"`, false}, {r.Mask(), false},
	} {
		for _, scheme := range []string{"Bearer ", "Basic "} {
			input := label + escapeLevels(
				test.value,
				depth,
			) + "\r\n" + scheme + framingTail + "\npublic"
			checkOverlapCanary(t, r, input, [4]bool{false, test.folds, false, test.folds})
		}
	}
}

func TestOverlapRegisteredAndEnvironmentValues(t *testing.T) {
	const registered, environment = "fixtureRegistered", "fixtureEnvironment"
	r := New(Options{Values: []string{registered}, Environment: []string{"APP_JWT=" + environment}})
	input := `msg "jwt":"password: ` + registered + `","public":"` + environment + "\"\r\n\t" + environment
	want := framingOutputs(r, input)
	for i, output := range want {
		if strings.Contains(output, registered) || strings.Contains(output, environment) {
			t.Fatalf("output %d exposed a registered value: %q", i, output)
		}
	}
	checkNestedStream(t, NewStream(r), input, want[2])
	checkNestedStream(t, NewDiagnosticStream(r), input, want[3])
}
