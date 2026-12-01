package command

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const combinedOutputFixture = "synthetic-combined-output-value"

func combinedOutputEnvironment() []string {
	return []string{"DEVSY_TEST_COMBINED_TOKEN=" + combinedOutputFixture}
}

func TestCombinedOutputErrorMasksTheCause(t *testing.T) {
	cause := errors.New("exit failed with " + combinedOutputFixture)
	err := WrapCombinedOutputError("public output", cause, combinedOutputEnvironment())
	require.ErrorIs(t, err, cause)
	assert.Contains(t, err.Error(), "public output")
	assert.NotContains(t, err.Error(), combinedOutputFixture)
	assert.True(t, MatchErrorOutput(err, func(s string) bool {
		return s == "public output: "+cause.Error()
	}))
}

func TestCombinedOutputErrorMasksTheCauseWithoutOutput(t *testing.T) {
	cause := errors.New("exit failed with " + combinedOutputFixture)
	for _, output := range []string{"", " \n\t"} {
		err := WrapCombinedOutputError(output, cause, combinedOutputEnvironment())
		require.ErrorIs(t, err, cause)
		assert.NotContains(t, err.Error(), combinedOutputFixture)
		assert.Contains(t, err.Error(), "exit failed")
	}
}

func TestCombinedOutputErrorMasksAFoldedHeaderInTheCause(t *testing.T) {
	const folded = "synthetic-folded-cause-value"
	cause := errors.New("request failed\nAuthorization: Bearer\n " + folded)
	for _, output := range []string{"", "public output"} {
		err := WrapCombinedOutputError(output, cause, nil)
		require.ErrorIs(t, err, cause)
		assert.NotContains(t, err.Error(), folded)
		assert.Contains(t, err.Error(), "request failed")
	}
}

func TestCombinedOutputErrorKeepsAPublicCauseUnwrapped(t *testing.T) {
	cause := errors.New("exit failed")
	assert.Same(t, cause, WrapCombinedOutputError("", cause, combinedOutputEnvironment()))
	assert.NoError(t, WrapCombinedOutputError("output", nil, nil))
}
