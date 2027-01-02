package clierr

import (
	"errors"
	"testing"

	"github.com/devsy-org/devsy/internal/imagepolicy"
	"github.com/stretchr/testify/assert"
)

func TestClassifyImageNotAllowedFromTheAgent(t *testing.T) {
	refusal := imagepolicy.Refuse("ubuntu is not on the allowed list")
	assert.Equal(t, CodeImageNotAllowed, Classify(errors.New("agent: "+refusal.Error())).Code)
}
