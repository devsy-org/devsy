package redact

import (
	"bytes"
	"os"
	"testing"

	"github.com/devsy-org/devsy/signals/redact/internal/credwords"
)

func TestCredentialWordTableMatchesFixture(t *testing.T) {
	t.Parallel()
	fixture, err := os.ReadFile("../fixtures/redact/credential_words.json")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(fixture, credwords.Table) {
		t.Fatal(
			"redact/internal/credwords/credential_words.json differs from fixtures/redact/credential_words.json",
		)
	}
}
