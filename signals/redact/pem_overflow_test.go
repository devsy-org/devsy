package redact

import (
	"strings"
	"testing"
)

func oversizedPEMBegin() string {
	return pemDashes + "BEGIN " + strings.Repeat("X", pemLabelMax+1) + pemDashes
}

func TestPEMOverflowHasNoMatchableEndLabel(t *testing.T) {
	t.Parallel()
	m := newPEMMatcher(false, "")
	if _, _, ok := pemFind(oversizedPEMBegin(), 0, &m); !ok || len(m.label) != 0 {
		t.Fatalf("overflow label: found=%v, length=%d; want true, 0", ok, len(m.label))
	}
	exact := newPEMMatcher(true, string(m.label))
	if exact.accepts(nil) || exact.accepts([]byte("rsa private key")) {
		t.Fatal("an overflowed label must not match an END")
	}
	if !pemMarkerAt(pemEndRSA, len(pemDashes)) {
		t.Fatal("marker detection must still recognize a normal END")
	}
}
