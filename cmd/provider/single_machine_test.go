package provider

import (
	"testing"

	"github.com/devsy-org/devsy/internal/flags/names"
	"github.com/spf13/pflag"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestExplicitSingleMachine(t *testing.T) {
	flags := pflag.NewFlagSet("set", pflag.ContinueOnError)
	flags.Bool(names.SingleMachine, false, "")
	assert.Nil(t, explicitSingleMachine(flags))

	require.NoError(t, flags.Parse([]string{"--" + names.SingleMachine + "=false"}))
	value := explicitSingleMachine(flags)
	require.NotNil(t, value)
	assert.False(t, *value)
}
