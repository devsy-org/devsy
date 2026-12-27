package feature

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestLoggableFeatureIDDropsURLCredentials(t *testing.T) {
	assert.Equal(t,
		"https://example.com/f.tgz",
		loggableFeatureID("https://user:pass@example.com/f.tgz?sig=abc#frag"),
	)
	assert.Equal(t, "ghcr.io/org/features/go:1", loggableFeatureID("ghcr.io/org/features/go:1"))
	assert.Equal(t, "./local", loggableFeatureID("./local"))
}
