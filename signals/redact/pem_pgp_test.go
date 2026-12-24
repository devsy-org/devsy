package redact

import (
	"strings"
	"testing"
)

const (
	pgpBegin  = pemDashes + "BEGIN PGP PRIVATE KEY BLOCK" + pemDashes
	pgpEnd    = pemDashes + "END PGP PRIVATE KEY BLOCK" + pemDashes
	pgpHeader = "Version: placeholder 0.0"
	pgpCRC    = "=ZZZZ"
)

func pgpBlock(eol string) string {
	return strings.Join([]string{
		pgpBegin, pgpHeader, "Comment: placeholder", "", pemBodyOne, pemBodyTwo, pgpCRC, pgpEnd, "",
	}, eol)
}

func TestRedactPGPPrivateBlockMasksOnce(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, eol := range []string{"\n", "\r\n"} {
		input := "before" + eol + pgpBlock(eol) + "after"
		want := "before" + eol + "***" + eol + "after"
		if got := r.Redact(input); got != want {
			t.Errorf("Redact(%q) = %q, want %q", input, got, want)
		}
		if !containsToken(input) {
			t.Errorf("containsToken missed %q", input)
		}
	}
	open := pgpBegin + "\n" + pgpHeader + "\n\n" + pemBodyOne + "\nmore"
	if got := r.Redact("x\n" + open); got != "x\n***" {
		t.Errorf("unterminated Redact = %q", got)
	}
	if !containsToken(open) {
		t.Error("containsToken missed an unterminated PGP block")
	}
}
