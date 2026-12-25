package provider

import (
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	diskOption   = "AWS_DISK_SIZE"
	regionOption = "AWS_REGION"
	zoneOption   = "ZONE"
)

func TestResolveOptionNames(t *testing.T) {
	config := &ProviderConfig{
		Name: "aws",
		Options: map[string]*types.Option{
			diskOption:   {},
			regionOption: {},
			zoneOption:   {},
		},
	}

	resolved, err := ResolveOptionNames(config, map[string]string{
		"DISK_SIZE":  "40",
		regionOption: "eu-west-1",
		zoneOption:   "a",
		"UNKNOWN":    "kept",
	})

	require.NoError(t, err)
	assert.Equal(t, map[string]string{
		diskOption:   "40",
		regionOption: "eu-west-1",
		zoneOption:   "a",
		"UNKNOWN":    "kept",
	}, resolved)
}

func TestResolveOptionNamesRejectsBothSpellings(t *testing.T) {
	config := &ProviderConfig{
		Name:    "aws",
		Options: map[string]*types.Option{diskOption: {}},
	}

	_, err := ResolveOptionNames(config, map[string]string{
		"DISK_SIZE": "40",
		diskOption:  "50",
	})

	assert.ErrorContains(t, err, "set the same value")
}
