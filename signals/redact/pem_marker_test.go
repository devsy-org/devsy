package redact

import (
	"strings"
	"testing"
)

func TestPEMMarkerIsNotInRedact(t *testing.T) {
	t.Parallel()
	got := (&Redactor{}).Redact(pemBeginRSA + "\n" + pemBodyOne + "\n")
	if strings.Contains(got, "unterminated") {
		t.Fatalf("Redact added a marker: %q", got)
	}
}
