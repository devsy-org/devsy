package inject

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPreferBinary(t *testing.T) {
	for base, want := range map[string]string{
		"https://example.com/releases":             "https://example.com/releases/devsy-agent-linux-amd64",
		"https://example.com/get?file=${BIN_NAME}": "https://example.com/get?file=devsy-agent-linux-amd64",
	} {
		urls := NewDownloadURLs(base)
		urls.PreferBinary(base, "devsy-agent")

		assert.Equal(t, want, urls.PreferredAmd)
	}
}
