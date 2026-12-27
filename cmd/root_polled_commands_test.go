package cmd

import (
	"strings"
	"testing"

	"github.com/devsy-org/devsy/internal/telemetry"
	"github.com/devsy-org/devsy/pkg/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommandsTheDesktopPollsSkipAnalyticsThere(t *testing.T) {
	root, _ := BuildRoot()

	for _, path := range []string{
		"context list",
		"gateway status",
		"machine list",
		"provider list",
		"workspace list",
	} {
		command, _, err := root.Find(strings.Fields(path))
		require.NoError(t, err, path)
		assert.Equal(t, config.BoolTrue, command.Annotations[telemetry.AnnotationSkipInUI], path)
	}
}
