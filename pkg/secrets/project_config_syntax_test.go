package secrets

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseProjectConfigNamesBrokenJSON(t *testing.T) {
	for _, data := range []string{
		"{ \"image\": \"ubuntu\", ",
		"// header\n{ \"image\": }",
	} {
		_, err := ParseProjectConfig([]byte(data))
		require.Error(t, err)
		assert.ErrorContains(t, err, "invalid JSON")
		assert.NotContains(t, err.Error(), "yaml")
	}

	_, err := ParseProjectConfig([]byte("\n\n{\"a\": \"sensitive\\qvalue\"}"))
	require.Error(t, err)
	assert.ErrorContains(t, err, "invalid JSON at line 3")
	assert.NotContains(t, err.Error(), "sensitive")

	_, err = ParseProjectConfig([]byte("secrets: [unclosed"))
	require.Error(t, err)
	assert.NotContains(t, err.Error(), "invalid JSON")
}
