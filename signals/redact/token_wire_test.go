package redact

import (
	"strings"
	"testing"
)

// tokenFamilies are built at run time so the source holds no token literal.
func tokenFamilies() map[string]string {
	return map[string]string{
		"github": "ghp_" + strings.Repeat("a1", 18),
		"pat":    "github_pat_" + strings.Repeat("Z9", 12),
		"jwt": "eyJ" + strings.Repeat(
			"h",
			6,
		) + ".eyJ" + strings.Repeat(
			"p",
			6,
		) + "." + strings.Repeat(
			"s",
			6,
		),
		"aws": "AKIA" + strings.Repeat("Q", 16),
		"pem": "-----BEGIN PRIVATE KEY-----\n" + strings.Repeat("M", 20) +
			"\n-----END PRIVATE KEY-----",
	}
}

func TestTokenShapesAreMaskedInTextAndRecords(t *testing.T) {
	t.Parallel()
	for name, token := range tokenFamilies() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r := New(Options{})
			for label, input := range map[string]string{
				"free text": "before " + token + " after\n",
				"prefixed":  "app-1  | note " + token + " end\n",
				"json":      `{"note":"x ` + strings.ReplaceAll(token, "\n", `\n`) + ` y","n":1}` + "\n",
			} {
				if got := r.Redact(
					input,
				); strings.Contains(got, token) ||
					strings.Contains(got, token[len(token)/2:]) {
					t.Fatalf("%s: token survived Redact: %q", label, got)
				}
				got := streamRuns(t, func() *chunkStream { return openStream(r) }, input)
				if strings.Contains(got, token[:len(token)-3]) {
					t.Fatalf("%s: token survived the stream: %q", label, got)
				}
			}
		})
	}
}

func TestTokenShapeKeepsSurroundingText(t *testing.T) {
	t.Parallel()
	got := New(Options{}).Redact("before " + tokenFamilies()["github"] + " after")
	if got != "before "+defaultMask+" after" {
		t.Fatalf("got %q", got)
	}
}
