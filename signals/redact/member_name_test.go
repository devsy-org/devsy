package redact

import (
	"strings"
	"testing"
)

func TestMemberNameDecoder(t *testing.T) {
	t.Parallel()
	tests := map[string]string{
		`plain-name`:   "plain-name",
		`pa\u0073s`:    "pas" + "s",
		`\ud83d\ude00`: "\U0001F600",
		`a\/b\"c\\d`:   `a/b"c\d`,
		`\u00e9`:       "\u00e9",
		`\ud83dx`:      "\ufffdx",
		`\u12`:         `\u12`,
		`trailing\`:    `trailing\`,
		`\n\t\b\f\r`:   "\n\t\b\f\r",
		`\x41`:         "x41",
	}
	for raw, want := range tests {
		if got := decodeMemberName(raw); got != want {
			t.Errorf("decodeMemberName(%q) = %q, want %q", raw, got, want)
		}
	}
}

func TestOverlongEscapedMemberNameDoesNotStall(t *testing.T) {
	t.Parallel()
	input := strings.Repeat(`"\u0061`+strings.Repeat("b", 380), 100) + "\n"
	stream := openStream(New(Options{}))
	got := stream.RedactChunk(input) + stream.Flush()
	if len(got) < len(input)/2 {
		t.Fatalf("output shrank from %d to %d", len(input), len(got))
	}
}

func TestMemberMaskerReadsALongEscapedName(t *testing.T) {
	t.Parallel()
	name := strings.Repeat(`\u0061`, 20) + `pa\u0073sword`
	for _, cut := range []int{0, 1, 70} {
		masker := memberMasker{mask: (&Redactor{}).jsonMask()}
		input := `"` + name + `":"` + nameCanary + `"`
		got := masker.write(input[:cut]) + masker.write(input[cut:]) + masker.flush()
		if strings.Contains(got, nameCanary) {
			t.Errorf("cut %d: %q", cut, got)
		}
	}
}
