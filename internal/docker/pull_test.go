//go:build !windows

package docker

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPullErrorSaysWhyDockerFailed(t *testing.T) {
	bin := writeScript(t, t.TempDir(), "docker-fake", `#!/bin/sh
echo "write /var/lib/docker: no space left on device" >&2
exit 1
`)

	err := (&DockerHelper{DockerCommand: bin}).Pull(
		context.Background(),
		PullOptions{Image: "alpine:3"},
	)

	require.Error(t, err)
	assert.Contains(t, err.Error(), "pull image alpine:3")
	assert.Contains(t, err.Error(), "no space left on device")
}
