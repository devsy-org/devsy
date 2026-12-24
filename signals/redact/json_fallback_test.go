package redact

import (
	"strings"
	"testing"
)

const pairDoc = "[1,2]"

type fallbackDoc struct {
	name, text, value string
}

// Each document makes the sanitizer give up on the whole value: the first lets
// a registered value cross its tokens, the second leaves one in the encoded
// result.
func fallbackDocs() []fallbackDoc {
	return []fallbackDoc{
		{"crossing tokens", pairDoc, pairDoc},
		{"in the encoded result", `{"a":"<"}`, `"a":"\u003c"`},
	}
}

// Without a registered value the same documents pass as they are.
func TestWholeDocumentFallbackNeedsARegisteredValue(t *testing.T) {
	t.Parallel()
	r := New(Options{Mask: strings.Repeat("<", 12<<20)})
	for _, doc := range fallbackDocs() {
		if got := r.Redact(
			doc.text,
		); got == sanitizeJSONOverRenderJSON ||
			len(got) > len(doc.text) {
			t.Errorf("%s: Redact returned %.60q", doc.name, got)
		}
	}
}
