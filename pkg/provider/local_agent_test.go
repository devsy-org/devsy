package provider

import (
	"testing"

	"github.com/devsy-org/devsy/internal/types"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/require"
)

func TestContainerAgentConfigIsLocal(t *testing.T) {
	for value, want := range map[types.StrBool]bool{config.BoolTrue: true, config.BoolFalse: false, "": false} {
		require.Equal(t, want, ContainerAgentConfig{Local: value}.IsLocal(), "local=%q", value)
	}
}
