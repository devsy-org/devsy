package log

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateFormat(t *testing.T) {
	assert.NoError(t, ValidateFormat(""))
	for _, format := range formatNames {
		assert.NoError(t, ValidateFormat(format))
	}
	assert.ErrorContains(t, ValidateFormat("raw"), `invalid log format "raw"`)
}

func TestValidateLevel(t *testing.T) {
	assert.NoError(t, ValidateLevel(""))
	assert.NoError(t, ValidateLevel(LevelInfoName))
	assert.ErrorContains(t, ValidateLevel("loud"), `invalid log level "loud"`)
}
