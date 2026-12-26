package tunnel

import (
	"testing"

	config2 "github.com/devsy-org/devsy/pkg/devcontainer/config"
	"github.com/stretchr/testify/assert"
)

func TestConfigPortAttributePrefersTheDeclaredKey(t *testing.T) {
	merged := &config2.MergedDevContainerConfig{}
	merged.PortsAttributes = map[string]config2.PortAttribute{
		"db:5432":   {Label: "database"},
		"3000-3010": {Label: "web"},
	}
	merged.OtherPortsAttributes = &config2.PortAttribute{Label: "other"}

	assert.Equal(t, "database", configPortAttribute(merged, "db:5432", 5432).Label)
	assert.Equal(t, "web", configPortAttribute(merged, "3001", 3001).Label)
	assert.Equal(t, "other", configPortAttribute(merged, "9000", 9000).Label)
}
