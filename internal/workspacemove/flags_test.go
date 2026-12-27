package workspacemove

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDockerFlagsAcceptTheHostAlreadyPassed(t *testing.T) {
	t.Setenv("DOCKER_HOST", "")

	flags, err := dockerFlags(
		[]string{"DOCKER_HOST=tcp://one:2375", "DOCKER_CONTEXT=work"}, "tcp://one:2375")
	require.NoError(t, err)
	assert.Equal(t, []string{"--context", "work"}, flags)

	_, err = dockerFlags([]string{"DOCKER_HOST=tcp://two:2375"}, "tcp://one:2375")
	require.ErrorContains(t, err, "DOCKER_HOST")
}
