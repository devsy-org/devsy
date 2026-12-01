package redact

import (
	"strings"
	"testing"
)

const maxEscapeDepth = 5

// escapeLevels escapes backslashes and quotes of text once per level, as each
// layer of a producer that logs the output of another one does.
func escapeLevels(text string, levels int) string {
	for range levels {
		text = strings.ReplaceAll(text, `\`, `\\`)
		text = strings.ReplaceAll(text, `"`, `\"`)
	}
	return text
}

func escapedDepthForms(name string, levels int) map[string]string {
	member := `"` + name + `":"` + canary + `"`
	return map[string]string{
		"object in text":   "msg=" + escapeLevels("{"+member+"}", levels),
		"mid line":         "prefix " + escapeLevels("{"+member+"}", levels) + " suffix",
		"bare member":      "payload " + escapeLevels(member, levels),
		"spaced member":    "payload " + escapeLevels(`"`+name+`" : "`+canary+`"`, levels),
		"header":           "hdr " + escapeLevels(name+": "+canary, levels),
		"string in object": `{"log":"` + escapeLevels("{"+member+"}", levels) + `"}`,
	}
}

func redactEveryPath(redactor *Redactor, input string) map[string]string {
	stream := NewStream(redactor)
	diagnostic := NewDiagnosticStream(redactor)
	return map[string]string{
		"Redact":           redactor.Redact(input),
		"RedactDiagnostic": redactor.RedactDiagnostic(input),
		"Stream":           stream.RedactChunk(input+"\n") + stream.Flush(),
		"DiagnosticStream": diagnostic.RedactChunk(input+"\n") + diagnostic.Flush(),
	}
}

func TestEscapedCredentialNamesAreMaskedAtAnyEscapeDepth(t *testing.T) {
	t.Parallel()
	redactor := New(Options{})
	for _, name := range credentialFields {
		for levels := range maxEscapeDepth + 1 {
			for form, input := range escapedDepthForms(name, levels) {
				for path, got := range redactEveryPath(redactor, input) {
					if strings.Contains(got, canary) {
						t.Errorf("%s, %d levels, %s, %s leaked: %q", name, levels, form, path, got)
					}
				}
			}
		}
	}
}
