package redact

import (
	"strings"
	"testing"
)

func TestEmbeddedDocumentWithEveryProbeByteIsNotDeleted(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: "[REDACTED]"})
	for _, input := range []string{
		`prefix {"a":"~^|#@%"} suffix {"b":"ok"}`,
		`k=v {"password":"x","a":"~^|#@%"}`,
	} {
		got := r.Redact(input)
		if !strings.Contains(got, "~^|#@%") && !strings.Contains(got, "[REDACTED]") {
			t.Fatalf("document deleted: %q gave %q", input, got)
		}
		if strings.Contains(input, "suffix") && !strings.Contains(got, `suffix {"b":"ok"}`) {
			t.Fatalf("text after the document lost: %q", got)
		}
		if strings.Contains(input, "password") && !strings.HasPrefix(got, "k=v {") {
			t.Fatalf("text before the document lost: %q", got)
		}
	}
}
