package restricted

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestHostVariables(t *testing.T) {
	value := map[string]string{
		"a": "${localEnv:GITHUB_TOKEN}",
		"b": "${env:AWS_KEY:fallback}",
		"c": "${localEnv:HOME}/x",
		"d": "${containerEnv:PATH}",
		"e": "${LOCALENV:A:${localEnv:B}}",
	}
	assert.Equal(t, []string{"A", "AWS_KEY", "B", "GITHUB_TOKEN"}, HostVariables(value))
	assert.Empty(t, HostVariableSettings(map[string]string{"c": "${localEnv:HOME}"}))
}
