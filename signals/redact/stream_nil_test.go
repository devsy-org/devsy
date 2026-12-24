package redact

import (
	"testing"
)

func TestNilStreamReceiverDropsInput(t *testing.T) {
	t.Parallel()
	var stream *chunkStream
	for _, chunk := range []string{"", "plain line\n", "password=fake-canary\n", "password=", "fake-canary"} {
		if got := stream.RedactChunk(chunk); got != "" {
			t.Errorf("RedactChunk(%q) on a nil chunkStream = %q, want nothing", chunk, got)
		}
	}
	if got := stream.Flush(); got != "" {
		t.Errorf("Flush on a nil chunkStream = %q, want nothing", got)
	}
}
