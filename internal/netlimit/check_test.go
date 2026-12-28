package netlimit

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestEscapesRefusesHostAccessSettings(t *testing.T) {
	for name, settings := range map[string]hostConfig{
		"DAC_READ_SEARCH":        {CapAdd: []string{"CAP_DAC_READ_SEARCH"}},
		"systempaths=unconfined": {MaskedPaths: []string{}},
	} {
		found := container{HostConfig: settings}
		assert.ErrorContains(t, found.escapes(), name)
	}
	ordinary := container{HostConfig: hostConfig{MaskedPaths: []string{"/proc/kcore"}}}
	assert.NoError(t, ordinary.escapes())
	assert.NoError(t, (&container{}).escapes())
}
