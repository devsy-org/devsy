package inject

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestPreferWorkspaceAgent(t *testing.T) {
	for base, want := range map[string]string{
		"https://example.com/releases":             "https://example.com/releases/devsy-agent-linux-amd64.bin",
		"https://example.com/get?file=${BIN_NAME}": "https://example.com/get?file=devsy-agent-linux-amd64.bin",
	} {
		urls := NewDownloadURLs(base)
		urls.PreferWorkspaceAgent(base)

		assert.Equal(t, want, urls.PreferredAmd)
	}
}
