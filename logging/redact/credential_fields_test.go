package redact

import (
	"slices"
	"strings"
	"testing"
)

const canary = "canary-value-7c1f"

func credentialFieldCases(name string) map[string]string {
	return map[string]string{
		"header":        name + ": " + canary,
		"header equals": name + "=" + canary,
		"spaced header": name + " :\t" + canary,
		"bare member":   "\"" + name + "\": \"" + canary + "\", \"public\": 1",
		"map dump":      "{'" + name + "': '" + canary + "'",
		"escaped json":  "log {\\\"" + name + "\\\": \\\"" + canary + "\\\"} end",
		"mid line":      "prefix {\"" + name + "\":\"" + canary + "\"} suffix",
		"truncated":     "prefix {\"a\":{\"" + name + "\":\"" + canary,
	}
}

func TestEveryCredentialFieldIsMaskedInEveryForm(t *testing.T) {
	r := New(Options{})
	for _, name := range CredentialFields() {
		for _, variant := range []string{name, strings.ToUpper(name), strings.ToLower(name)} {
			for form, input := range credentialFieldCases(variant) {
				for _, got := range []string{r.Redact(input), r.RedactDiagnostic(input)} {
					if strings.Contains(got, canary) {
						t.Errorf("%s %q leaked: %q", form, variant, got)
					}
				}
			}
		}
	}
}

func TestCredentialFieldsAgreeAcrossTextAndStructuredPaths(t *testing.T) {
	r := New(Options{Mask: "HIDDEN"})
	for _, name := range CredentialFields() {
		if mask, ok := r.MaskCredentialField(strings.ToUpper(name)); !ok || mask != "HIDDEN" {
			t.Errorf("MaskCredentialField(%q) = %q, %v", name, mask, ok)
		}
		json := `{"outer":{"` + name + `":"` + canary + `"},"list":[{"` + name + `":"` + canary + `"}]}`
		got := r.Redact(json)
		if strings.Contains(got, canary) || !strings.Contains(got, "HIDDEN") {
			t.Errorf("JSON key %q: %q", name, got)
		}
		if got := r.Redact(name + ": " + canary); got != name+": HIDDEN" {
			t.Errorf("header %q: %q", name, got)
		}
	}
}

func TestRequiredCredentialFieldsStayListed(t *testing.T) {
	fields := CredentialFields()
	for _, want := range []string{
		"Authorization", "Proxy-Authorization", "Cookie", "Set-Cookie", "Cookie2", "Set-Cookie2",
		"X-Api-Key", "X-Auth-Token",
	} {
		if !slices.Contains(fields, want) {
			t.Errorf("%q is not a credential field", want)
		}
	}
	fields[0] = "changed"
	if CredentialFields()[0] == "changed" {
		t.Fatal("CredentialFields returned the shared slice")
	}
}

func TestFoldedCredentialHeadersAreMaskedInDiagnostics(t *testing.T) {
	r := New(Options{})
	for _, name := range CredentialFields() {
		input := "before\n" + name + ":\n  " + canary + "\n  " + canary + "-more\nafter\n"
		stream := NewDiagnosticStream(r)
		got := stream.RedactChunk(input) + stream.Flush()
		if strings.Contains(got, canary) || !strings.HasSuffix(got, "after\n") {
			t.Errorf("folded %q: %q", name, got)
		}
		if got := r.RedactDiagnostic(input); strings.Contains(got, canary) {
			t.Errorf("folded %q one shot: %q", name, got)
		}
	}
}

func TestOrdinaryLinesWithCredentialWordsAreUnchanged(t *testing.T) {
	r := New(Options{})
	for _, line := range []string{
		"cookie jar is ready",
		"X-Api-Keys: none configured",
		"x-api-key-name: public",
		"X-Request-Id: abc123",
		"{\"x-api-keyring\": \"public\"}",
		"Authorizations pending: 3",
		"prefix {\"public\":\"value\"} suffix",
	} {
		if got := r.Redact(line); got != line {
			t.Errorf("%q changed to %q", line, got)
		}
	}
}
