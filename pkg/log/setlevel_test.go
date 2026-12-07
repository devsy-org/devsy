package log

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSetLevelChangesLoggerAfterInit(t *testing.T) {
	restoreLogger(t)
	Init(Config{Level: LevelWarnName})
	assert.False(t, DebugEnabled())

	require.NoError(t, SetLevel(LevelDebugName))
	assert.True(t, DebugEnabled())

	require.NoError(t, SetLevel(""))
	assert.True(t, DebugEnabled(), "an empty name keeps the level")

	assert.ErrorContains(t, SetLevel("loud"), `invalid log level "loud"`)
	assert.True(t, DebugEnabled(), "an invalid name keeps the level")
}
