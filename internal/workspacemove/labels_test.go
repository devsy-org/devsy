package workspacemove

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCarriedLabelsDropEarlierMoves(t *testing.T) {
	labels := map[string]string{
		"dev.containers.id": "abc",
		LabelMoveID:         "earlier-move",
		LabelMoveHelper:     "earlier-move",
		"app":               "notes",
	}
	assert.Equal(t, []string{"app", "dev.containers.id"}, carriedLabels(labels))
}

func TestSamePlatformRefusesAnotherProcessorType(t *testing.T) {
	require.NoError(t, samePlatform("laptop", "linux/x86_64", "server", "linux/x86_64"))
	err := samePlatform("laptop", "linux/aarch64", "server", "linux/x86_64")
	require.ErrorContains(t, err, "laptop is linux/aarch64 and server is linux/x86_64")
}

func TestSameDaemonIsRefused(t *testing.T) {
	require.NoError(t, sameDaemon("laptop", "aaa", "server", "bbb"))
	require.NoError(t, sameDaemon("laptop", "", "server", ""))
	require.ErrorContains(t, sameDaemon("laptop", "aaa", "server", "aaa"), "same Docker host")
}
