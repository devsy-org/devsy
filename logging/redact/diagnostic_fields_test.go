package redact

import (
	"slices"
	"strings"
	"testing"
)

const diagnosticTestMask = "<masked>"

func TestDiagnosticFieldEditsPreserveTextOutsideFields(t *testing.T) {
	const prefix = "docs https://viewer@docs.example.test/guide literal-example\ncaf\u00e9 x-aPi-kEy: "
	const eol = "\r\n"
	const middle = eol + "ordinary next line" + eol + "Cookie: "
	const suffix = eol + "public tail"
	const folded = "alpha" + eol + "\tbeta"
	const input = prefix + folded + middle + "gamma" + suffix
	const mask = diagnosticTestMask
	r := New(Options{Values: []string{"literal-example"}, Mask: mask})
	got := r.DiagnosticFieldEdits(input)
	second := len(prefix + folded + middle)
	want := []DiagnosticFieldEdit{
		{Start: len(prefix), End: len(prefix + folded), Replacement: mask},
		{Start: second, End: second + len("gamma"), Replacement: mask},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("edits = %#v, want %#v", got, want)
	}
	wantText := prefix + mask + middle + mask + suffix
	if edited := applyDiagnosticFieldEdits(input, got); edited != wantText {
		t.Fatalf("edited text = %q, want %q", edited, wantText)
	}
}

func TestDiagnosticFieldEditsUseSharedFoldFormatting(t *testing.T) {
	for _, input := range []string{
		"notice\nAuthorization:\n Basic example\npublic",
		"notice\nProxy-Authorization: example\r next example\rpublic",
		"notice\n\"X-Auth-Token\": sample\r\n next example\r\npublic",
		"notice\n\"Cookie\": \"example\"\n public detail",
		"notice\nCookie: first\n\n public detail",
	} {
		want := (*Redactor)(nil).RedactDiagnostic(input)
		edits := (*Redactor)(nil).DiagnosticFieldEdits(input)
		if got := applyDiagnosticFieldEdits(input, edits); len(edits) == 0 || got != want {
			t.Fatalf("edited text = %q, want %q", got, want)
		}
	}
}

func TestDiagnosticFieldEditsClassifyCompleteFolds(t *testing.T) {
	const suffix = "\r\npublic record"
	for _, r := range []*Redactor{nil, New(Options{Mask: diagnosticTestMask})} {
		marker := r.Mask()
		for _, format := range []struct {
			prefix string
			fold   string
		}{
			{prefix: "Authorization: ", fold: "\r\nBasic example"},
			{prefix: `"Cookie": `, fold: "\r\n\tfolded text"},
			{prefix: "X-Api-Key: ", fold: "\r\n\tfolded text"},
		} {
			decorated := format.prefix + marker + format.fold
			edits := r.DiagnosticFieldEdits(decorated + suffix)
			want := []DiagnosticFieldEdit{{
				Start: len(format.prefix), End: len(decorated), Replacement: marker,
			}}
			if !slices.Equal(edits, want) {
				t.Fatalf("fold edits = %#v, want %#v", edits, want)
			}
			got := applyDiagnosticFieldEdits(decorated+suffix, edits)
			if got != format.prefix+marker+suffix {
				t.Fatalf("unexpected field formatting: %q", got)
			}
		}
	}
}

func TestDiagnosticFieldEditsSkipCompleteMasks(t *testing.T) {
	for _, r := range []*Redactor{nil, New(Options{Mask: diagnosticTestMask})} {
		marker := r.Mask()
		for _, label := range []string{"Cookie: ", `"Cookie": `} {
			input := label + marker + "\r\npublic record"
			if got := r.DiagnosticFieldEdits(input); len(got) != 0 {
				t.Fatalf("fully masked field received edits: %#v", got)
			}
		}
	}
}

func TestDiagnosticFieldEditsSizeBound(t *testing.T) {
	const header = " notice\nCookie: fixture"
	r := New(Options{})
	for _, size := range []int{64<<10 - 1, 64 << 10, 64<<10 + 1} {
		input := strings.Repeat("p", size-len(header)) + header
		start := size - len("fixture")
		if size > 64<<10 {
			start = 0
		}
		want := []DiagnosticFieldEdit{{Start: start, End: size, Replacement: r.Mask()}}
		if got := r.DiagnosticFieldEdits(input); !slices.Equal(got, want) {
			t.Errorf("edits for %d bytes = %#v, want %#v", size, got, want)
		}
	}
}

func TestDiagnosticFieldEditsLeavePlainTextAlone(t *testing.T) {
	for _, input := range []string{"", "public text\n\tpublic continuation", "Content-Type: text/plain"} {
		if got := (*Redactor)(nil).DiagnosticFieldEdits(input); len(got) != 0 {
			t.Fatalf("edits for %q = %#v, want none", input, got)
		}
	}
}

func TestNormalizeDiagnosticFieldEditsMergesCoveredRanges(t *testing.T) {
	first := DiagnosticFieldEdit{Start: 1, End: 4, Replacement: diagnosticTestMask}
	second := DiagnosticFieldEdit{Start: 3, End: 8, Replacement: `"<masked>"`}
	third := DiagnosticFieldEdit{Start: 8, End: 9, Replacement: diagnosticTestMask}
	got := normalizeDiagnosticFieldEdits([]DiagnosticFieldEdit{third, second, first, first})
	first.End = second.End
	want := []DiagnosticFieldEdit{first, third}
	if !slices.Equal(got, want) {
		t.Fatalf("normalized edits = %#v, want %#v", got, want)
	}
}

func applyDiagnosticFieldEdits(input string, edits []DiagnosticFieldEdit) string {
	var output strings.Builder
	from := 0
	for _, edit := range edits {
		output.WriteString(input[from:edit.Start])
		output.WriteString(edit.Replacement)
		from = edit.End
	}
	output.WriteString(input[from:])
	return output.String()
}
