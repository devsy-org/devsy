package redact

import (
	"testing"
)

const (
	pemDashes   = "-----"
	pemBeginRSA = pemDashes + "BEGIN RSA PRIVATE KEY" + pemDashes
	pemEndRSA   = pemDashes + "END RSA PRIVATE KEY" + pemDashes
	pemBodyOne  = "canary-aaaa1111"
	pemBodyTwo  = "canary-bbbb2222"
)

func TestPEMOpenMatchesOracle(t *testing.T) {
	t.Parallel()
	rng := uint32(5)
	for range 100000 {
		text := randomTokenText(&rng)
		gotLabel, got := pemOpenIn(text)
		if wantLabel, want := oraclePEMOpen(text); got != want || gotLabel != wantLabel {
			t.Fatalf(
				"pemOpenIn(%q) = %q %v, oracle says %q %v",
				text,
				gotLabel,
				got,
				wantLabel,
				want,
			)
		}
	}
}
