package provider

import (
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
)

const (
	secretOption  = "TOKEN"
	plainOption   = "PLAIN"
	unknownOption = "UNKNOWN"
)

func TestMaskPasswordValuesHidesSecretsAndUnknownOptions(t *testing.T) {
	values := map[string]config.OptionValue{
		secretOption:  {Value: "typed"},
		plainOption:   {Value: "visible"},
		"EMPTY":       {},
		unknownOption: {Value: "maybe-secret"},
	}
	definitions := map[string]*types.Option{
		secretOption: {Password: true},
		plainOption:  {},
		"EMPTY":      {Password: true},
	}

	masked := MaskPasswordValues(values, definitions)

	assert.Equal(t, MaskedOptionValue, masked[secretOption].Value)
	assert.Equal(t, "visible", masked[plainOption].Value)
	assert.Empty(t, masked["EMPTY"].Value)
	assert.Equal(t, MaskedOptionValue, masked[unknownOption].Value)
	assert.Equal(t, "typed", values[secretOption].Value)
}

func TestMaskPasswordDefaultsLeavesTheOriginalAlone(t *testing.T) {
	definitions := map[string]*types.Option{
		secretOption: {Password: true, Default: "preset"},
		plainOption:  {Default: "visible"},
	}

	masked := MaskPasswordDefaults(definitions)

	assert.Equal(t, MaskedOptionValue, masked[secretOption].Default)
	assert.Equal(t, "visible", masked[plainOption].Default)
	assert.Equal(t, "preset", definitions[secretOption].Default)
}
