package redact

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
)

// reuseMasks are masks on both sides of sanitizeJSONDirectMask, of bytes JSON
// leaves alone, escapes to two bytes and escapes to six.
func reuseMasks() []string {
	var masks []string
	for _, unit := range []string{"<", "\"", "M", "\u2028a"} {
		lengths := []int{sanitizeJSONDirectMask, sanitizeJSONDirectMask + 1}
		if unit == "<" || unit == "\"" {
			lengths = append(lengths, 100, 1000)
		}
		for _, n := range lengths {
			masks = append(masks, strings.Repeat(unit, n)[:n])
		}
	}
	return masks
}

// reuseValues are the registries to try for a mask: none, the mask itself, a
// probe byte, a value that is not one, and a credential whose value is the
// mask.
func reuseValues(mask string) [][]string {
	return [][]string{
		nil, {mask}, {"!"}, {nestedSecret}, {"password=" + mask}, {"!", nestedSecret, mask},
	}
}

// reuseSeeds are strings of the JSON and stream fuzzers and fixtures, then
// clean text, credential words, tokens, a PEM block, documents nested 0 to 4
// levels, escapes and invalid UTF-8.
func reuseSeeds(t *testing.T, mask string) []string {
	t.Helper()
	seeds := []string{
		"",
		"{}",
		"[]",
		"[1,2,3]",
		`{"a":{"b":[true,false,null]}}`,
		`{"a":"\u00e9\n\"x\"\\"}`,
		"[1,]",
		"{a:1}",
		"[1,2]",
		`{"a":[1,{"b":null}]}`,
		"[1e5,-0.5]",
		`["\u00e9"]`,
		`{"api_token":"x","n":1}`,
		"{'db_password': 'x'}",
		"app-1  | {\n  \"password\": \"x\"\n}\n",
		"it's \"quoted {\"secret\":[1,{\"a\":\"b\"}]} end",
		`"Authorization": "Bearer x",`,
		`"password":`,
		`'token' :  "a\"b" ,`,
		"zq9canary",
		"x zq9canary y",
		pemBeginRSA + "\ncanary-aaaa1111\n" + pemEndRSA + "\n",
		pemBeginRSA + "\nunterminated",
		"lorem ipsum ",
		strings.Repeat("lorem ipsum ", 50),
		"password=x",
		"password: hunter2 token=abc",
		"api_key=" + nestedSecret,
		nestedSecret,
		"x " + nestedSecret + " y",
		"Bearer abc.def",
		"Basic Zm9vOmJhcg==",
		"ghp_" + strings.Repeat(
			"a",
			36,
		),
		"eyJabcdefg.eyJabcdefg.sig",
		"AK" + "IA" + strings.Repeat("Q", 16),
		"a\"b\\c\n<>&\u2028\u2029",
		"caf\u00e9 \U0001F600",
		"\xff\xfe password=x \xff",
		"\x00\x1f\x7f",
		mask,
		"x " + mask + " y",
		"password=" + mask,
		"password=" + mask + " token=" + mask,
		"!",
		"a!b",
		"!!!password=x!!!",
		`{"k":"password=x","!":"!"}`,
	}
	for levels := 0; levels <= 4; levels++ {
		doc := `{"k":"x ` + nestedSecret + ` password=zz","m":"` + mask[:min(len(mask), 8)] + `"}`
		seeds = append(seeds, wrapString(t, doc, levels), wrapString(t, "password="+mask, levels))
	}
	return seeds
}

type reuseCounts struct{ cases, doc, sameAsRedact, differsAsRedact int }

// A checked string takes the output of its probe redaction when no mask was
// written in it, and that must be the output of redacting it again with the
// real mask. For every mask, registry and seed, SanitizeJSON and Redact of the
// seed as it stands, as a JSON string nested 1, 2 and 4 rounds and in an
// object, give the same result with the output reused as with the string
// redacted twice. The seeds hold documents nested 0 to 4 rounds themselves.
// The string case is also compared with Redact of the value, and where the two
// part ways, as they do for a registered value that is the mask, they must do
// so alike in both paths.
func TestReusedProbeOutputEqualsRedactingTwice(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var total reuseCounts
	t.Cleanup(func() {
		t.Logf(
			"%d seeds, %d documents compared; string result equals Redact in %d, parts from it in %d (alike in both paths)",
			total.cases,
			total.doc,
			total.sameAsRedact,
			total.differsAsRedact,
		)
	})
	for _, mask := range reuseMasks() {
		t.Run(fmt.Sprintf("%d bytes of %.3q", len(mask), mask), func(t *testing.T) {
			t.Parallel()
			var counts reuseCounts
			for _, values := range reuseValues(mask) {
				reused := New(Options{Values: values, Mask: mask})
				twice := *reused
				twice.noReuse = true
				for _, seed := range reuseSeeds(t, mask) {
					checkReuseSeed(t, [2]*Redactor{reused, &twice}, seed, &counts)
				}
			}
			mu.Lock()
			defer mu.Unlock()
			total.cases += counts.cases
			total.doc += counts.doc
			total.sameAsRedact += counts.sameAsRedact
			total.differsAsRedact += counts.differsAsRedact
		})
	}
}

func reuseDocs(t *testing.T, seed string) []string {
	t.Helper()
	docs := []string{seed}
	for _, levels := range []int{1, 2, 4} {
		docs = append(docs, wrapString(t, seed, levels))
	}
	one := wrapString(t, seed, 1)
	return append(docs, `{"k":`+one+`,"n":[`+one+`]}`)
}

func checkReuseSeed(t *testing.T, pair [2]*Redactor, seed string, counts *reuseCounts) {
	t.Helper()
	reused, twice := pair[0], pair[1]
	counts.cases++
	for _, doc := range reuseDocs(t, seed) {
		counts.doc++
		got, want := encodeAny(
			t,
			reused.SanitizeJSON([]byte(doc)),
		), encodeAny(
			t,
			twice.SanitizeJSON([]byte(doc)),
		)
		if got != want {
			t.Errorf("mask %d bytes, values %q, doc %.80q: SanitizeJSON reused %.80q, twice %.80q",
				len(reused.Mask()), reused.values, doc, got, want)
		}
		if got, want := reused.Redact(doc), twice.Redact(doc); got != want {
			t.Errorf("mask %d bytes, values %q, doc %.80q: Redact reused %.80q, twice %.80q",
				len(reused.Mask()), reused.values, doc, got, want)
		}
	}
	checkReuseString(t, pair, seed, counts)
}

// stringResult is the string SanitizeJSON returns for seed as a JSON string
// and the string Redact returns for it, or the mask when a registered value
// holds the whole of it, both normalized as json.Marshal writes them.
func stringResult(t *testing.T, r *Redactor, seed string) (string, string) {
	t.Helper()
	got, _ := r.SanitizeJSON([]byte(mustMarshalString(t, seed))).(string)
	want := r.Mask()
	if !r.matchesString(seed) {
		want = r.Redact(seed)
	}
	return mustMarshalString(t, got), mustMarshalString(t, want)
}

// Where SanitizeJSON and Redact of the value part ways, as they do for a
// registered value that is the mask, they must part the same way with the
// output reused and with the string redacted twice.
func checkReuseString(t *testing.T, pair [2]*Redactor, seed string, counts *reuseCounts) {
	t.Helper()
	reused, twice := pair[0], pair[1]
	got, want := stringResult(t, reused, seed)
	gotTwice, wantTwice := stringResult(t, twice, seed)
	if got != gotTwice || want != wantTwice {
		t.Errorf(
			"mask %d bytes, values %q, seed %.80q: reused %.80q and %.80q, twice %.80q and %.80q",
			len(reused.Mask()),
			reused.values,
			seed,
			got,
			want,
			gotTwice,
			wantTwice,
		)
	}
	if got == want {
		counts.sameAsRedact++
	} else {
		counts.differsAsRedact++
	}
}

func encodeAny(t *testing.T, value any) string {
	t.Helper()
	data, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
