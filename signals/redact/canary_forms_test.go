package redact

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
)

// canaryForms lists every encoding a canary must not appear in.
func canaryForms(canary string) []string {
	quoted := strconv.Quote(canary)
	query, path := url.QueryEscape(canary), url.PathEscape(canary)
	forms := []string{
		canary,
		quoted[1 : len(quoted)-1],
		query,
		path,
		lowerPercent(query),
		lowerPercent(path),
		base64.StdEncoding.EncodeToString([]byte(canary)),
		base64.RawStdEncoding.EncodeToString([]byte(canary)),
		base64.URLEncoding.EncodeToString([]byte(canary)),
		base64.RawURLEncoding.EncodeToString([]byte(canary)),
	}
	for _, escapeHTML := range []bool{true, false} {
		var buffer bytes.Buffer
		encoder := json.NewEncoder(&buffer)
		encoder.SetEscapeHTML(escapeHTML)
		if encoder.Encode(canary) == nil {
			encoded := strings.TrimSuffix(buffer.String(), "\n")
			forms = append(forms, encoded[1:len(encoded)-1])
		}
	}
	sort.Strings(forms)
	return slices.Compact(forms)
}

// corpusCanaryMatch keeps literal and base64 checks case-sensitive. Only the
// expected URL forms are compared against percent-normalized output.
func corpusCanaryMatch(output, percentNormalized, canary string) string {
	for _, form := range canaryForms(canary) {
		if strings.Contains(output, form) {
			return form
		}
	}
	for _, form := range []string{url.QueryEscape(canary), url.PathEscape(canary)} {
		normalized := lowerPercent(form)
		if strings.Contains(normalized, "%") && strings.Contains(percentNormalized, normalized) {
			return form
		}
	}
	return ""
}

func TestCorpusCanaryMatchPercentCase(t *testing.T) {
	t.Parallel()
	const canary = "A/B?"
	for _, output := range []string{"A%2FB%3F", "A%2fB%3f", "A%2fB%3F", "A%2FB%3f"} {
		if corpusCanaryMatch(output, lowerPercent(output), canary) == "" {
			t.Errorf("missed URL form %q", output)
		}
	}
	for _, output := range []string{"a%2fB%3F", "A%2fb%3F", "A%2gB%3F"} {
		if corpusCanaryMatch(output, lowerPercent(output), canary) != "" {
			t.Errorf("matched different URL form %q", output)
		}
	}
	const invalid = "literal%Az"
	if lowerPercent(invalid) != invalid {
		t.Error("changed a malformed percent escape")
	}
}
