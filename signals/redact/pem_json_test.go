package redact

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestRedactPEMBlockKeepsDocumentsOutsideTheBlock(t *testing.T) {
	t.Parallel()
	input := "{\"a\":1}\n" + pemBeginRSA + "\n[\"fake-one\"]\n" + pemEndRSA + "\n{\"password\":\"fake-two\"}\n"
	got := (*Redactor)(nil).Redact(input)
	if got != "{\"a\":1}\n***\n{\"password\":\"***\"}\n" {
		t.Fatalf("got %q", got)
	}
}

func TestJSONPEMOverflowRemainsOpenForDocument(t *testing.T) {
	t.Parallel()
	data, err := json.Marshal([]any{pemAfter, oversizedPEMBegin(), pemEndRSA, 12, true})
	if err != nil {
		t.Fatal(err)
	}
	r := New(Options{})
	want := []any{pemAfter, defaultMask, defaultMask, defaultMask, defaultMask}
	if got := r.SanitizeJSON(data); !reflect.DeepEqual(got, want) {
		t.Fatal("SanitizeJSON did not preserve the prefix and mask through the document end")
	}
	encoded, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if got := r.Redact(string(data)); got != string(encoded) {
		t.Fatal("Redact did not preserve the JSON array and mask through the document end")
	}
}
