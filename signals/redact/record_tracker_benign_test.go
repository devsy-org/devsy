package redact

import (
	"strings"
	"testing"
)

// A record cut anywhere still masks the credential member it holds.
func TestTruncatedStructuredRecordsStillMask(t *testing.T) {
	t.Parallel()
	canary := expandCanaries(t, "{{canary:t}}")
	for name, record := range map[string]string{
		"pretty":   "{\n  \"user\": \"ann\",\n  \"password\": \"" + canary + "\",\n  \"n\": 1\n}\n",
		"array":    "[\n  {\"token\": \"" + canary + "\"},\n  {\"id\": 2}\n]\n",
		"prefixed": "app-1  | {\n  \"secret\": \"" + canary + "\"\n}\n",
		"deep":     "{\"a\": {\"b\": [1, {\"api_key\": \"" + canary + "\"}]}}\n",
	} {
		for cut := 1; cut <= len(record); cut++ {
			stream := openStream(New(Options{}))
			got := stream.RedactChunk(record[:cut]) + stream.Flush()
			if strings.Contains(got, canary[:12]) {
				t.Fatalf("%s cut at %d leaked: %q", name, cut, got)
			}
		}
	}
}
