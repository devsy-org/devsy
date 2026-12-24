package redact

import (
	"strings"
	"testing"
)

const (
	documentStartCanary = "{{canary:docstart}}"
	maskedTokenTail     = "token=*** tail"
)

// A credential value that is itself a JSON document starts where the document
// starts. The text rules own it, so it is masked whole, as without document
// scanning. The wanted outputs are what the text rules alone produce.
func TestCredentialValueStartingAtDocumentStartIsMaskedWhole(t *testing.T) {
	t.Parallel()
	tests := map[string]struct{ in, want string }{
		"key value object": {
			in:   `token={"a":"` + documentStartCanary + `"} tail`,
			want: maskedTokenTail,
		},
		"key value array": {
			in:   `token=["` + documentStartCanary + `"] tail`,
			want: maskedTokenTail,
		},
		"colon object": {
			in:   `password: {"a":"` + documentStartCanary + `"}`,
			want: "password: ***",
		},
		"authorization header": {
			in:   `Authorization: {"a":"` + documentStartCanary + `"}`,
			want: "Authorization: ***",
		},
		"flag value": {
			in:   `--token {"a":"` + documentStartCanary + `"}`,
			want: "--token ***",
		},
		"nested array value": {
			in:   `api_key={"k":["` + documentStartCanary + `"]}`,
			want: "api_key=***",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			got := New(Options{}).Redact(tt.in)
			if strings.Contains(got, documentStartCanary) {
				t.Errorf("credential value leaked: %s", got)
			}
			if got != tt.want {
				t.Errorf("Redact(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
