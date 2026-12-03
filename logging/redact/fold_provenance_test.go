package redact

import "testing"

const (
	foldFixtureMask   = "[FILTERED]"
	foldFixtureValue  = "comment"
	foldFixtureScheme = "Basic"
)

func TestBareFoldValueProvenance(t *testing.T) {
	for _, tt := range []struct {
		value string
		want  bool
	}{
		{"", false},
		{foldFixtureMask, false},
		{foldFixtureMask + " \t", false},
		{foldFixtureMask + " ] trailing", true},
		{`"note"`, false},
		{"\"note\" \t", false},
		{`"note" trailing`, true},
		{`\"note\"`, false},
		{`\"note\" trailing`, true},
		{escapeLevels(`"note"`, 3), false},
		{escapeLevels(`"note"`, 3) + " trailing", true},
		{`"note`, true},
		{`\"note`, true},
		{foldFixtureValue, true},
	} {
		if got := bareValueMayContinue(tt.value, foldFixtureMask); got != tt.want {
			t.Errorf("continuation for %q: got %t, want %t", tt.value, got, tt.want)
		}
	}
	const openMask = `"filtered`
	if !bareValueMayContinue(openMask, openMask) {
		t.Fatal("an open quote still has continuation when it resembles the mask")
	}
	if bareValueMayContinue(foldFixtureMask, " \t"+foldFixtureMask) {
		t.Fatal("a padded mask alone does not have continuation")
	}
}

func TestBareFoldRequiresAcceptedFrameAtEnd(t *testing.T) {
	const text = "label note"
	frame := fieldFrame{schemeLabel: -1}
	for _, exact := range []bool{false, true} {
		for _, tt := range []struct {
			span fieldSpan
			want authorizationFold
		}{
			{fieldSpan{}, noAuthorizationFold},
			{fieldSpan{start: 6, end: len(text) - 1}, noAuthorizationFold},
			{fieldSpan{start: 6, end: len(text)}, emptyAuthorizationFold},
		} {
			frame.last = tt.span
			if got := frame.foldAtEnd(text, foldFixtureMask, exact); got != tt.want {
				t.Errorf(
					"fold for exact=%t, span=%+v: got %d, want %d",
					exact, tt.span, got, tt.want,
				)
			}
		}
	}
}

func TestBareSpanEndPreservesPlainRecordBoundary(t *testing.T) {
	for _, tt := range []struct {
		value, separator, next string
		extend                 bool
	}{
		{foldFixtureValue, "\n", foldFixtureScheme, true},
		{`"note`, "\r\n", foldFixtureScheme, true},
		{`"note"`, "\r", foldFixtureScheme, false},
		{foldFixtureMask, "\n", foldFixtureScheme, false},
		{foldFixtureValue, "\n\n", foldFixtureScheme, false},
		{foldFixtureValue, "\n", "basically", false},
	} {
		text := tt.value + tt.separator + tt.next
		scan := fieldScan{text: text, mask: foldFixtureMask}
		want := len(tt.value)
		if got := scan.bareSpanEnd(0); got != want {
			t.Errorf("plain span end for %q: got %d, want %d", text, got, want)
		}
		scan.folded = true
		if tt.extend {
			want = len(text)
		}
		if got := scan.bareSpanEnd(0); got != want {
			t.Errorf("diagnostic span end for %q: got %d, want %d", text, got, want)
		}
	}
}
