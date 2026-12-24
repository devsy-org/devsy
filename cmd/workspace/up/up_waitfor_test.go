package up

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidateWaitFor(t *testing.T) {
	for value, valid := range map[string]bool{
		"":                  true,
		"postCreateCommand": true,
		"postStartCommand":  true,
		"postAttachCommand": false,
		"postCreate":        false,
	} {
		cmd := &UpCmd{}
		cmd.WaitFor = value

		err := cmd.validateWaitFor()

		assert.Equal(t, valid, err == nil, value)
	}
}
