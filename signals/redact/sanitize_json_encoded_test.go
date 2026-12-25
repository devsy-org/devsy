package redact

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"
)

func escapingMasks() map[string]string {
	return map[string]string{
		"angle":      strings.Repeat("<", 1000),
		"ampersand":  strings.Repeat("&", 1000),
		"control":    strings.Repeat("\x01", 1000),
		"quote":      strings.Repeat(`"`, 1000),
		"line sep":   strings.Repeat("\u2028", 400),
		"invalid":    strings.Repeat("\xff", 1000),
		"two byte":   strings.Repeat("\u00e9", 1000),
		"four byte":  strings.Repeat("\U0001F600", 500),
		"ascii":      strings.Repeat("M", 1000),
		"short html": "<<<<<<<<",
	}
}

func objectsInput(count int, key string) string {
	return "[" + strings.TrimSuffix(strings.Repeat(`{"`+key+`":0},`, count), ",") + "]"
}

// The output budget counts the bytes json.Marshal writes: a mask of < is six
// bytes per character in the output.
func TestSanitizeJSONOutputBudgetCountsEncodedBytes(t *testing.T) {
	t.Parallel()
	for name, mask := range escapingMasks() {
		r := New(Options{Mask: mask})
		for _, count := range []int{1, 100, 700, 3000, 8000} {
			out := r.SanitizeJSON([]byte(objectsInput(count, "token")))
			encoded, err := json.Marshal(out)
			if err != nil || len(encoded) > sanitizeJSONRendered {
				t.Fatalf("%s %d objects: %d bytes rendered", name, count, len(encoded))
			}
		}
	}
}

func TestJSONStringLenIsTheLengthMarshalWrites(t *testing.T) {
	t.Parallel()
	cases := []string{
		"",
		"ascii text",
		escapingMask,
		"\"\\",
		"\b\f\n\r\t",
		"\x00\x01\x1f\x7f",
		"\u2028\u2029",
		"\xff\xfe",
		"\u00e9",
		"\U0001F600",
		"a\xc3",
		"\xed\xa0\x80",
		"x\u2028y<z>&\"q\\",
		string(rune(utf8.MaxRune)),
	}
	for name, mask := range escapingMasks() {
		cases = append(cases, name+mask)
	}
	for _, text := range cases {
		encoded, _ := json.Marshal(text)
		got := jsonStringLen(text)
		// Go 1.23 writes an invalid byte as the six bytes of \ufffd, newer
		// Go as the three bytes of U+FFFD: the count is the larger.
		if got != len(encoded) && (utf8.ValidString(text) || got < len(encoded)) {
			t.Fatalf("%q: jsonStringLen %d, Marshal wrote %d", text, got, len(encoded))
		}
	}
}

// boundaryCase is count objects of {"token":"<mask>"} with a mask of maskLen
// bytes, some with the six letter key apikey, which writes a byte more.
type boundaryCase struct {
	count, maskLen, longer int
	over                   bool
}

func (c boundaryCase) output() any {
	r := New(Options{Mask: strings.Repeat("M", c.maskLen)})
	members := make([]string, c.count)
	for i := range members {
		members[i] = `{"token":0}`
		if i < c.longer {
			members[i] = `{"apikey":0}`
		}
	}
	return r.SanitizeJSON([]byte("[" + strings.Join(members, ",") + "]"))
}

// 683 objects with a 6,128 byte mask write 4,194,304 bytes, and 98 with a
// 42,786 byte mask write one byte less.
func TestSanitizeJSONOutputBudgetBoundaryIsExact(t *testing.T) {
	t.Parallel()
	for name, test := range map[string]boundaryCase{
		"exactly the limit": {683, 6128, 0, false},
		"one byte under":    {98, 42786, 0, false},
		"one byte over":     {683, 6128, 1, true},
		"three bytes over":  {683, 6128, 3, true},
	} {
		out := test.output()
		encoded, _ := json.Marshal(out)
		if marker := out == sanitizeJSONOverRender; marker != test.over {
			t.Fatalf("%s: marker is %v with %d bytes rendered", name, marker, len(encoded))
		}
		if !test.over && len(encoded) > sanitizeJSONRendered {
			t.Fatalf("%s: %d bytes", name, len(encoded))
		}
	}
	for want, test := range map[int]boundaryCase{
		sanitizeJSONRendered: {683, 6128, 0, false}, sanitizeJSONRendered - 1: {98, 42786, 0, false},
	} {
		if out, _ := json.Marshal(test.output()); len(out) != want {
			t.Fatalf("the boundary document is %d bytes, want %d", len(out), want)
		}
	}
}

func maskLengths() []int {
	return []int{
		1,
		1000,
		8 << 10,
		1 << 20,
		2<<20 - 1000,
		12 << 20,
		sanitizeJSONMaskMax,
		sanitizeJSONMaskMax + 1,
	}
}

// A mask over the output budget costs no more than the document: the marker
// comes back before the mask is encoded or copied. A document that fits stays
// under sanitizeJSONBytes.
//
//nolint:paralleltest // allocation counters are per process
func TestSanitizeJSONLongMaskAllocatesNothingProportionalToTheMask(t *testing.T) {
	docs := map[string]string{
		"string with dashes": `"----"`,
		"pem array":          `["` + pemBeginRSA + `","a"]`,
		"credential member":  `{"password":"x"}`,
		"pem string":         `"` + pemBeginRSA + `"`,
	}
	for _, size := range maskLengths() {
		for _, char := range []string{"M", "<"} {
			r := New(Options{Mask: strings.Repeat(char, size)})
			for name, doc := range docs {
				var out any
				data := []byte(doc)
				allocated := allocatedBy(func() { out = r.SanitizeJSON(data) })
				limit := uint64(sanitizeJSONBytes)
				if out == sanitizeJSONOverRender {
					limit = 1 << 20
				}
				t.Logf("%s mask %s x %d: %d bytes", name, char, size, allocated)
				if allocated > limit {
					t.Errorf(
						"%s mask %s x %d: %d bytes allocated, limit %d",
						name,
						char,
						size,
						allocated,
						limit,
					)
				}
			}
		}
	}
}

// A private key pass that is within the budget does not count twice: the masks
// it writes are the strings the walk then charges.
func TestSanitizeJSONPrivateKeyPassIsNotChargedTwice(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: strings.Repeat("M", 1000)})
	input := `["` + pemBeginRSA + `"` + strings.Repeat(`,"a"`, 3500) + "]"
	out := r.SanitizeJSON([]byte(input))
	encoded, _ := json.Marshal(out)
	if out == sanitizeJSONOverRender || len(encoded) > sanitizeJSONRendered {
		t.Fatalf("%d bytes rendered, withheld: %v", len(encoded), out == sanitizeJSONOverRender)
	}
}

// Keys that mask to one text get aliases, and the aliases count: the document
// is withheld exactly when it would write more than the limit.
func TestSanitizeJSONAliasedKeysAreCharged(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: strings.Repeat("M", 1000), Values: []string{"leak"}})
	for count := 4100; count <= 4200; count += 3 {
		members := make([]string, count)
		size := 2 + count - 1 + count*2
		for i := range members {
			members[i] = fmt.Sprintf(`"a-leak-%05d":0`, i)
			size += 1002
			if i > 0 {
				size += len(fmt.Sprintf("_%d", i))
			}
		}
		out := r.SanitizeJSON([]byte("{" + strings.Join(members, ",") + "}"))
		if marker := out == sanitizeJSONOverRender; marker != (size > sanitizeJSONRendered) {
			t.Fatalf("%d keys, %d bytes: marker is %v", count, size, marker)
		}
	}
}
