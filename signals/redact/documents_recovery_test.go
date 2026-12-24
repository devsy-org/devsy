package redact

import (
	"strings"
	"testing"
)

const (
	malformedJSONInput    = `broken {"\u0043ookie":"{{canary:malformed}}","note":"public context",}`
	embeddedPasswordInput = `password='before {"public":true} {{canary:fragment}}' public tail`
)

func TestRecoverMalformedCredentialKey(t *testing.T) {
	t.Parallel()
	got := New(Options{}).Redact(malformedJSONInput)
	if strings.Contains(got, "{{canary:malformed}}") ||
		!strings.Contains(got, `"note":"public context"`) {
		t.Errorf("malformed JSON leaked or lost a public field: %s", got)
	}
}

func TestCredentialSpansAcrossDocumentFragments(t *testing.T) {
	t.Parallel()
	got := New(Options{}).Redact(embeddedPasswordInput)
	if strings.Contains(got, "{{canary:fragment}}") || !strings.HasSuffix(got, " public tail") {
		t.Errorf("credential surrounding a JSON fragment leaked or lost context: %s", got)
	}
}
