package netlimit

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestEscapesRefusesHostAccessSettings(t *testing.T) {
	for name, settings := range map[string]hostConfig{
		"DAC_READ_SEARCH":        {CapAdd: []string{"CAP_DAC_READ_SEARCH"}},
		"systempaths=unconfined": {MaskedPaths: []string{}},
	} {
		found := container{HostConfig: settings}
		require.ErrorContains(t, found.escapes(), name)
	}
	ordinary := container{HostConfig: hostConfig{MaskedPaths: []string{"/proc/kcore"}}}
	assert.NoError(t, ordinary.escapes())
	assert.NoError(t, (&container{}).escapes())
}
