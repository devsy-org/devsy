package redact

import (
	"testing"
)

const (
	labEndEC  = pemDashes + "END EC PRIVATE KEY" + pemDashes
	labBeginE = pemDashes + "BEGIN EC PRIVATE KEY" + pemDashes
	labRemain = "CANARYREMAIN"
)

type labelPair struct{ name, begin, end string }

func mismatchedPairs() []labelPair {
	return []labelPair{
		{"rsa begin ec end", pemBeginRSA, labEndEC},
		{"rsa begin pgp end", pemBeginRSA, pgpEnd},
		{"pgp begin rsa end", pgpBegin, pemEndRSA},
		{"pgp begin ec end", pgpBegin, labEndEC},
	}
}

func TestRedactMismatchedEndIsBody(t *testing.T) {
	t.Parallel()
	r := New(Options{})
	for _, pair := range mismatchedPairs() {
		input := pair.begin + "\nCANARYBODYONE\n" + pair.end + "\n" + labRemain + "\n"
		if got := r.Redact(input); got != "***" {
			t.Errorf("%s: Redact = %q", pair.name, got)
		}
		if !containsToken(input) {
			t.Errorf("%s: containsToken missed the block", pair.name)
		}
	}
	matched := pemBeginRSA + "\nCANARYBODYONE\n" + pemEndRSA + "\n" + labRemain
	if got := r.Redact(matched); got != "***\n"+labRemain {
		t.Errorf("matched Redact = %q", got)
	}
}
