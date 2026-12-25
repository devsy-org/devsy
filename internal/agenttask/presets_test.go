package agenttask

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseAgent(t *testing.T) {
	_, err := ParseAgent("nobody")
	require.ErrorContains(t, err, "unknown agent")

	custom, err := ParseAgent(`mine=./agent.sh "$DEVSY_TASK" --flag=1`)
	require.NoError(t, err)
	assert.Equal(t, `./agent.sh "$DEVSY_TASK" --flag=1`, custom.Command)
	assert.Empty(t, MissingLogin(custom, nil))

	claude, err := ParseAgent("claude")
	require.NoError(t, err)
	assert.Equal(t,
		[]string{"CLAUDE_CODE_OAUTH_TOKEN", "ANTHROPIC_API_KEY"}, MissingLogin(claude, nil))
	assert.Empty(t, MissingLogin(claude, []string{"ANTHROPIC_API_KEY"}))
}
