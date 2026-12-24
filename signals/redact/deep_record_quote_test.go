package redact

import "testing"

func TestRedactMasksMalformedCredentialGroup(t *testing.T) {
	t.Parallel()
	const input = `{"password": {'label': 'sample (draft)'}, "note": "public"}`
	const want = `{"password": ***, "note": "public"}`
	if got := New(Options{}).Redact(input); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestDeepRecordTracksQuotesAtTokenBoundaries(t *testing.T) {
	t.Parallel()
	for _, quote := range []byte{'"', '\''} {
		record := deepRecord{depth: 1}
		for _, c := range []byte{':', ' ', quote, '\\', quote, ']', '}'} {
			record.feed(c)
		}
		if record.depth != 1 {
			t.Fatalf("depth inside %q = %d, want 1", quote, record.depth)
		}
		record.feed(quote)
		record.feed(']')
		if record.depth != 0 {
			t.Fatalf("depth after %q = %d, want 0", quote, record.depth)
		}
	}
}

func TestDeepRecordKeepsApostropheInBareWord(t *testing.T) {
	t.Parallel()
	record := deepRecord{depth: 1}
	for _, c := range []byte("don't]") {
		record.feed(c)
	}
	if record.depth != 0 {
		t.Fatalf("depth after bare word and close = %d, want 0", record.depth)
	}
}
