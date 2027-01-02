package isolation

import (
	"testing"

	"github.com/devsy-org/devsy/pkg/provider"
	"github.com/stretchr/testify/assert"
)

const (
	msb   = provider.MicrosandboxDriver
	apple = provider.AppleDriver
)

func TestRuntime(t *testing.T) {
	tests := []struct {
		name    string
		config  provider.ProviderConfig
		driver  string
		runtime string
	}{
		{name: "docker", driver: provider.DockerDriver},
		{name: "microsandbox driver", driver: msb, runtime: msb},
		{name: "apple driver", driver: apple, runtime: apple},
		{
			name: "released docker-sandbox",
			config: provider.ProviderConfig{Source: provider.ProviderSource{
				Github: "devsy-org/devsy-provider-docker-sandbox@v1.1.0",
			}},
			runtime: "docker-sandbox",
		},
		{
			name:    "declared",
			config:  provider.ProviderConfig{Name: "firecracker", Isolation: MicroVM},
			driver:  "external",
			runtime: "firecracker",
		},
		{name: "external without declaration", driver: "external"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			runtime, ok := Runtime(&test.config, test.driver)
			assert.Equal(t, test.runtime, runtime)
			assert.Equal(t, test.runtime != "", ok)
		})
	}
}

func TestPick(t *testing.T) {
	picked, ok := Pick([]Candidate{
		{Provider: apple, Runtime: apple, Initialized: true},
		{Provider: "msb", Runtime: msb},
		{Provider: "sbx", Runtime: "docker-sandbox", Initialized: true},
	})
	assert.True(t, ok)
	assert.Equal(t, "sbx", picked.Provider)

	_, ok = Pick([]Candidate{{Provider: "msb", Runtime: msb}})
	assert.False(t, ok)
}

func TestValidate(t *testing.T) {
	assert.NoError(t, Validate(""))
	assert.NoError(t, Validate(Strong))
	assert.Error(t, Validate("weak"))
}
